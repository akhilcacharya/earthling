package node

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

const (
	segmentSize = 64 << 20
	maxRecord   = 64 << 20
)

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

// eventLog is a folder of segments, each named after its first event. A record
// is a length, the data and a checksum of the data.
type eventLog struct {
	dir  string
	file *os.File
	size int64
}

func segments(dir string) ([]int64, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []int64
	for _, e := range entries {
		if name, ok := strings.CutSuffix(e.Name(), ".events"); ok {
			n, err := strconv.ParseInt(name, 10, 64)
			if err != nil {
				return nil, fmt.Errorf("unexpected file %s in the log", e.Name())
			}
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out, nil
}

func segmentPath(dir string, first int64) string {
	return filepath.Join(dir, fmt.Sprintf("%016d.events", first))
}

var errTorn = errors.New("the record is incomplete")

// damage is a record that cannot be read, with more after it than a crash leaves.
type damage struct {
	event   int64 // its number
	segment int64 // the first event of its file
	good    int64 // how much of that file is whole
	err     error
}

func (d *damage) Error() string {
	return fmt.Sprintf("event %d in the log is damaged: %v", d.event, d.err)
}
func (d *damage) Unwrap() error { return d.err }

// readLog calls f with every record from the one numbered from on. good is the
// length of the last segment up to the last whole record.
func readLog(dir string, from int64, f func(number int64, data []byte) error) (next, good int64, err error) {
	starts, err := segments(dir)
	if err != nil {
		return 0, 0, err
	}
	next = 1
	for i, first := range starts {
		last := i == len(starts)-1
		if !last && starts[i+1] <= from {
			next = starts[i+1]
			continue
		}
		if i > 0 && first != next {
			return 0, 0, fmt.Errorf("the log is missing events %d to %d", next, first-1)
		}
		next = first
		file, err := os.Open(segmentPath(dir, first))
		if err != nil {
			return 0, 0, err
		}
		good = 0
		r := bufio.NewReaderSize(file, 1<<20)
		for {
			data, err := readRecord(r)
			if err == io.EOF {
				break
			}
			if err != nil {
				// Only a crash part way through the very last write may leave this, or
				// room for that write which was never filled in.
				if last && errors.Is(err, errTorn) && onlyZeros(r) {
					break
				}
				file.Close()
				return 0, 0, &damage{next, first, good, err}
			}
			if next >= from {
				if err := f(next, data); err != nil {
					file.Close()
					return 0, 0, err
				}
			}
			good += int64(len(data)) + 8
			next++
		}
		file.Close()
	}
	return next, good, nil
}

func onlyZeros(r io.ByteReader) bool {
	for {
		b, err := r.ReadByte()
		if err != nil {
			return err == io.EOF
		}
		if b != 0 {
			return false
		}
	}
}

func readRecord(r io.Reader) ([]byte, error) {
	var head [4]byte
	if _, err := io.ReadFull(r, head[:]); err == io.EOF {
		return nil, io.EOF
	} else if err != nil {
		return nil, errTorn
	}
	size := binary.LittleEndian.Uint32(head[:])
	if size == 0 || size > maxRecord {
		return nil, errTorn
	}
	data := make([]byte, size+4)
	if _, err := io.ReadFull(r, data); err != nil {
		return nil, errTorn
	}
	body := data[:size]
	if crc32.Checksum(body, castagnoli) != binary.LittleEndian.Uint32(data[size:]) {
		return nil, errTorn
	}
	return body, nil
}

// setAside copies the end of a file in the log to a file of its own, unless there is
// nothing in it. A cut then never loses anything for good. It gives how much it kept.
func setAside(path string, good, next int64) (int, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	tail, err := io.ReadAll(io.NewSectionReader(f, good, 1<<62))
	if err != nil || len(bytes.Trim(tail, "\x00")) == 0 {
		return 0, err
	}
	for i := 0; ; i++ {
		cut := filepath.Join(filepath.Dir(path), fmt.Sprintf("%016d-%d.cut", next, i))
		if _, err := os.Stat(cut); err == nil {
			continue // from an earlier time
		}
		return len(tail), writeFile(cut, tail)
	}
}

// Repair cuts the log off before its first damaged record, and keeps what it cuts off
// in files beside it. It gives the last event that is left and how many bytes were cut.
func Repair(dir string) (last int64, cut int, err error) {
	store, err := openStore(filepath.Join(dir, "store.db")) // so that no node is running
	if err != nil {
		return 0, 0, err
	}
	defer store.db.Close()
	snap, err := readSnapshot(dir)
	if err != nil {
		return 0, 0, err
	}
	logDir := filepath.Join(dir, "log")
	next, _, err := readLog(logDir, 1, func(int64, []byte) error { return nil })
	bad := (*damage)(nil)
	if err == nil {
		return next - 1, 0, nil
	} else if !errors.As(err, &bad) {
		return 0, 0, err
	}
	if snap != nil && snap.Number >= bad.event {
		return 0, 0, fmt.Errorf("event %d is damaged, but the saved state is newer, from event %d. Cutting the log there would lose what is still whole", bad.event, snap.Number)
	}
	if bad.event == 1 {
		return 0, 0, errors.New("the first event is damaged, so there is nothing to go on from")
	}
	starts, err := segments(logDir)
	if err != nil {
		return 0, 0, err
	}
	// The newest first, so that a crash on the way leaves a log with the same damage.
	for _, first := range slices.Backward(starts) {
		path := segmentPath(logDir, first)
		if first < bad.segment {
			break
		}
		good := int64(0)
		if first == bad.segment {
			good = bad.good
		}
		n, err := setAside(path, good, max(first, bad.event))
		if err != nil {
			return 0, 0, err
		}
		cut += n
		if first == bad.segment {
			err = os.Truncate(path, good)
		} else {
			err = os.Remove(path)
		}
		if err != nil {
			return 0, 0, err
		}
	}
	return bad.event - 1, cut, syncDir(logDir)
}

// openLog gets ready to append, cutting off a last record that a crash left
// incomplete.
func openLog(dir string, next, good int64) (*eventLog, error) {
	l := &eventLog{dir: dir}
	starts, err := segments(dir)
	if err != nil {
		return nil, err
	}
	if len(starts) == 0 {
		return l, l.newSegment(next)
	}
	l.file, err = os.OpenFile(segmentPath(dir, starts[len(starts)-1]), os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	if err := l.file.Truncate(good); err != nil {
		return nil, err
	}
	if _, err := l.file.Seek(good, io.SeekStart); err != nil {
		return nil, err
	}
	l.size = good
	return l, l.file.Sync()
}

func (l *eventLog) newSegment(first int64) error {
	if l.file != nil {
		if err := l.file.Close(); err != nil {
			return err
		}
	}
	var err error
	l.file, err = os.OpenFile(segmentPath(l.dir, first), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	l.size = 0
	return syncDir(l.dir)
}

// append writes records numbered from first and returns once they are on disk.
func (l *eventLog) append(first int64, records [][]byte) error {
	if l.size >= segmentSize {
		if err := l.newSegment(first); err != nil {
			return err
		}
	}
	var b []byte
	for _, data := range records {
		b = binary.LittleEndian.AppendUint32(b, uint32(len(data)))
		b = append(b, data...)
		b = binary.LittleEndian.AppendUint32(b, crc32.Checksum(data, castagnoli))
	}
	if _, err := l.file.Write(b); err != nil {
		return err
	}
	l.size += int64(len(b))
	return l.file.Sync()
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// writeFile replaces a file so that a crash leaves either the old or the new one.
func writeFile(path string, data []byte) error {
	f, err := os.OpenFile(path+".new", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	err = errors.Join(err, f.Sync(), f.Close())
	if err != nil {
		return err
	}
	if err := os.Rename(path+".new", path); err != nil {
		return err
	}
	return syncDir(filepath.Dir(path))
}
