package node

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestJoinedFilesSplitAgain(t *testing.T) {
	for _, tt := range []struct {
		main   string
		others map[string]string
	}{
		{"a", nil},
		{"-- FILE x\n", nil},
		{"a\n", map[string]string{"B.earth": "b\n", "A/C.earth": "", "A.earth": "\n\n"}},
	} {
		all, clear := joinFiles(tt.main, tt.others)
		main, others, err := splitFiles(all)
		if !clear || err != nil || main != tt.main || len(others) != len(tt.others) || strings.TrimSpace(others["B.earth"]) != strings.TrimSpace(tt.others["B.earth"]) {
			t.Errorf("%q became %q, %q, %v", all, main, others, err)
		}
	}
	line := func(name string) string { return "-------- FILE " + name + " --------\n" }
	for _, bad := range []string{
		"x = 1\n" + line("A.earth"),
		line("A.earth") + line("B.earth"),
		line("Main.earth") + "x\n",
		line("Main.earth") + line("Main.earth"),
		line("Main.earth") + line("B.earth") + line("A.earth"),
		line("Main.earth") + line("A.earth") + line("A.earth"),
		line("Main.earth") + line("../A.earth"),
		line("Main.earth") + line("/A.earth"),
		line("Main.earth") + line("a.earth"),
		line("Main.earth") + line("A.txt"),
		line("Main.earth") + "x\n" + line("A.earth") + "no end",
	} {
		if main, others, err := splitFiles(bad); err == nil {
			t.Errorf("%q was split into %q and %q", bad, main, others)
		}
	}
	if _, clear := joinFiles("a\n"+line("B.earth"), nil); clear {
		t.Error("a file with such a line in it was joined")
	}
}

const (
	mainOfTwo  = "module Two exposing (app)\nimport Parts.Words exposing (Model, empty)\napp : App Model ()\napp = { init = empty, incoming = \\_ -> Nothing, update = \\_ _ m -> ( m, [] ), view = \\m -> Html.text m.words, codec = Codec.auto }\n"
	wordsOfTwo = "module Parts.Words exposing (Model, empty)\ntype alias Model = { words : String }\nempty : Model\nempty = { words = \"from the other file\" }\n"
)

func TestBuildOfSeveralFiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write := func(name, text string) {
		path := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(path), 0o700)
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// The main file may be called anything, even what a standard module is called.
	write("App.earth", mainOfTwo)
	write("Parts/Words.earth", wordsOfTwo)
	write("Parts/Unused.earth", "module Parts.Unused exposing (x)\n")
	p, err := BuildFile(filepath.Join(dir, "App.earth"))
	if err != nil {
		t.Fatal(err)
	}
	source, _ := joinFiles(mainOfTwo, map[string]string{"Parts/Words.earth": wordsOfTwo})
	n := &Node{opt: Options{Log: log.New(io.Discard, "", 0)}, quit: make(chan struct{}), buildLimit: buildLimit}
	again, err := n.compile(source)
	if err != nil {
		t.Fatal(err)
	}
	if again.Root != p.Root {
		t.Error("it is another app when built from its source")
	}

	for _, tt := range []struct {
		others map[string]string
		want   string
	}{
		{map[string]string{"Parts/Words.earth": wordsOfTwo, "Parts/Z.earth": "x"}, "files that it does not use"},
		{map[string]string{"Parts/Words.earth": wordsOfTwo, "List.earth": "x"}, "List.earth has the name of a standard module"},
		{map[string]string{"Parts/Words.earth": wordsOfTwo, "App.earth": "x"}, "App.earth has the name of a standard module"},
		{map[string]string{"Parts/Words.earth": strings.Replace(wordsOfTwo, "\"from", "1 + \"from", 1)}, "Parts/Words.earth, line 4, column 23: The right side"},
		{map[string]string{"Parts/Other.earth": wordsOfTwo}, "Line 2, column 1: I cannot find a module called `Parts.Words`."},
	} {
		source, _ := joinFiles(mainOfTwo, tt.others)
		if _, err := n.compile(source); err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("got  %v\nwant %s", err, tt.want)
		}
	}
}
