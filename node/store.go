package node

import (
	"errors"
	"slices"

	bolt "go.etcd.io/bbolt"
	"time"

	"github.com/akhilcacharya/earthling/core"
)

var bucket = []byte("boxes")

// store keeps boxes on disk by hash.
type store struct{ db *bolt.DB }

func openStore(path string) (*store, error) {
	db, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: time.Second})
	if errors.Is(err, bolt.ErrTimeout) {
		return nil, errors.New("this node is already running")
	}
	if err != nil {
		return nil, err
	}
	err = db.Update(func(tx *bolt.Tx) error {
		_, err := tx.CreateBucketIfNotExists(bucket)
		return err
	})
	return &store{db}, err
}

func (s *store) get(h core.Hash) ([]byte, error) {
	var data []byte
	err := s.db.View(func(tx *bolt.Tx) error {
		data = slices.Clone(tx.Bucket(bucket).Get(h[:]))
		return nil
	})
	if err == nil && data == nil {
		err = errors.New("it is not in the store")
	}
	return data, err
}

// put saves boxes, all or none.
func (s *store) put(boxes map[core.Hash][]byte) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(bucket)
		for h, data := range boxes {
			if err := b.Put(h[:], data); err != nil {
				return err
			}
		}
		return nil
	})
}

// sweep deletes every box that keep does not hold.
func (s *store) sweep(keep map[core.Hash]bool) (deleted int, err error) {
	err = s.db.Update(func(tx *bolt.Tx) error {
		var old [][]byte
		b := tx.Bucket(bucket)
		err := b.ForEach(func(k, _ []byte) error {
			if !keep[core.Hash(k)] {
				old = append(old, slices.Clone(k))
			}
			return nil
		})
		for _, k := range old {
			err = errors.Join(err, b.Delete(k))
		}
		deleted = len(old)
		return err
	})
	return deleted, err
}
