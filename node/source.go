package node

import (
	"errors"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// The source of an app that is made of several files is kept, given and read as one
// text. Each file starts with a line that names it. The main file comes first and is
// always called Main.earth; the others follow in the order of their names. An app that
// is one file is just that file.

const mainFile = "Main.earth"

var fileLine = regexp.MustCompile(`(?m)^-------- FILE (.*) --------$`)

// fileName is what a file with a module in it can be called. It cannot lead out of its
// folder.
var fileName = regexp.MustCompile(`^[A-Z][A-Za-z0-9_]*(/[A-Z][A-Za-z0-9_]*)*\.earth$`)

// joinFiles makes one text of the main file and the others, by name. It is false if the
// text could be split in another way.
func joinFiles(main string, others map[string]string) (string, bool) {
	clear := !fileLine.MatchString(main)
	if len(others) == 0 {
		return main, clear
	}
	var b strings.Builder
	add := func(name, text string) {
		b.WriteString("-------- FILE " + name + " --------\n" + text)
		if !strings.HasSuffix(text, "\n") {
			b.WriteString("\n")
		}
	}
	add(mainFile, main)
	for _, name := range slices.Sorted(maps.Keys(others)) {
		add(name, others[name])
		clear = clear && !fileLine.MatchString(others[name])
	}
	return b.String(), clear
}

// splitFiles is the opposite of joinFiles.
func splitFiles(source string) (main string, others map[string]string, err error) {
	lines := fileLine.FindAllStringSubmatchIndex(source, -1)
	if len(lines) == 0 {
		return source, nil, nil
	}
	bad := errors.New("Its files are not put together as they should be.")
	others = map[string]string{}
	for i, at := range lines {
		name, end := source[at[2]:at[3]], len(source)
		if i+1 < len(lines) {
			end = lines[i+1][0]
		}
		text := strings.TrimPrefix(source[at[1]:end], "\n")
		_, twice := others[name]
		switch {
		case i == 0 && at[0] == 0 && name == mainFile:
			main = text
		case i == 0 || twice || name == mainFile || !fileName.MatchString(name):
			return "", nil, bad
		default:
			others[name] = text
		}
	}
	// This also refuses files in another order, and a text that is no more than one.
	if again, _ := joinFiles(main, others); again != source {
		return "", nil, bad
	}
	return main, others, nil
}
