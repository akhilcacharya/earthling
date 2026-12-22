package compiler

import (
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Pos is a place in a source file, counted from 1.
type Pos struct{ Line, Col int }

// Error is a mistake in the source, told in whole sentences.
type Error struct {
	File string // empty for the program itself, if it has no file
	Pos  Pos
	Text string
}

func (e *Error) Error() string {
	at := fmt.Sprintf("%d:%d: %s", e.Pos.Line, e.Pos.Col, e.Text)
	if e.File != "" {
		at = e.File + ":" + at
	}
	return at
}

func fail(at Pos, format string, args ...any) {
	panic(&Error{"", at, fmt.Sprintf(format, args...)})
}

type kind int

const (
	end      kind = iota
	lower         // a name such as count
	upper         // a name such as Just
	word          // a reserved word
	number        // value in num
	text          // value in text
	char          // code in num
	symbol        // an operator or punctuation
	negate        // a minus sign that belongs to what follows it
	field         // .name straight after a value; the text has no dot
	accessor      // .name on its own
)

type token struct {
	kind kind
	text string
	num  *big.Int
	pos  Pos
}

func (t token) describe() string {
	switch t.kind {
	case end:
		return "the end of this part of the code"
	case text:
		return "some text"
	}
	return "`" + t.text + "`"
}

var reserved = map[string]bool{"module": true, "exposing": true, "import": true, "type": true,
	"alias": true, "let": true, "in": true, "case": true, "of": true, "if": true, "then": true, "else": true}

const symbolChars = "+-*/^=<>&|:.!\\"

func lex(src string) []token {
	var out []token
	pos := Pos{1, 1}
	afterSpace := true
	// take moves past n bytes, counting columns in characters.
	take := func(n int) string {
		s := src[:n]
		src = src[n:]
		for _, c := range s {
			if c == '\n' {
				pos = Pos{pos.Line + 1, 1}
			} else {
				pos.Col++
			}
		}
		return s
	}
	while := func(from int, ok func(rune) bool) int {
		for i, c := range src[from:] {
			if !ok(c) {
				return from + i
			}
		}
		return len(src)
	}
	if !utf8.ValidString(src) {
		fail(pos, "This file is not valid UTF-8.")
	}
	for len(src) > 0 {
		start := pos
		c, _ := utf8.DecodeRuneInString(src)
		add := func(k kind, s string) { out = append(out, token{kind: k, text: s, pos: start}) }
		space := false
		switch {
		case c == ' ' || c == '\n' || c == '\r':
			take(1)
			space = true
		case c == '\t':
			fail(start, "I found a tab. Indent with spaces instead.")
		case strings.HasPrefix(src, "--"):
			take(while(0, func(c rune) bool { return c != '\n' }))
			space = true
		case strings.HasPrefix(src, "{-"):
			depth := 0
			for {
				if strings.HasPrefix(src, "{-") {
					depth++
					take(2)
				} else if strings.HasPrefix(src, "-}") {
					depth--
					take(2)
				} else if src == "" {
					fail(start, "This comment is never closed. Add -} at its end.")
				} else {
					_, n := utf8.DecodeRuneInString(src)
					take(n)
				}
				if depth == 0 {
					break
				}
			}
			space = true
		case unicode.IsLetter(c):
			part := func() string {
				return take(while(0, func(c rune) bool { return unicode.IsLetter(c) || unicode.IsDigit(c) || c == '_' }))
			}
			name := part()
			// A name from a module, such as List.map, is one token.
			for unicode.IsUpper(c) && len(src) > 1 && src[0] == '.' {
				next, _ := utf8.DecodeRuneInString(src[1:])
				if !unicode.IsLetter(next) {
					break
				}
				c = next
				name += take(1) + part()
			}
			switch {
			case reserved[name]:
				add(word, name)
			case unicode.IsUpper(c):
				add(upper, name)
			default:
				add(lower, name)
			}
		case c >= '0' && c <= '9':
			s := take(while(0, func(c rune) bool { return unicode.IsLetter(c) || unicode.IsDigit(c) || c == '_' }))
			base, digits := 10, s
			if strings.HasPrefix(s, "0x") {
				base, digits = 16, s[2:]
			}
			n, ok := new(big.Int).SetString(digits, base)
			if !ok || strings.Contains(s, "_") {
				fail(start, "I cannot read `%s` as a whole number.", s)
			}
			if strings.HasPrefix(src, ".") && len(src) > 1 && src[1] >= '0' && src[1] <= '9' {
				fail(start, "I found a decimal number. This language has whole numbers only.")
			}
			out = append(out, token{kind: number, text: s, num: n, pos: start})
		case c == '"':
			if strings.HasPrefix(src, `"""`) {
				fail(start, "Text over several lines is not supported yet.")
			}
			take(1)
			var b strings.Builder
			for {
				if src == "" || src[0] == '\n' {
					fail(start, "This text is missing its closing quote.")
				}
				if src[0] == '"' {
					take(1)
					break
				}
				if src[0] == '\\' {
					b.WriteRune(escape(src, pos, take))
					continue
				}
				_, n := utf8.DecodeRuneInString(src)
				b.WriteString(take(n))
			}
			add(text, b.String())
		case c == '\'':
			take(1)
			var r rune
			newline := strings.HasPrefix(src, "\n")
			if strings.HasPrefix(src, "\\") {
				r = escape(src, pos, take)
			} else {
				var n int
				r, n = utf8.DecodeRuneInString(src)
				take(n)
			}
			if !strings.HasPrefix(src, "'") || newline {
				fail(start, "I was expecting one character between single quotes. Text goes in double quotes.")
			}
			take(1)
			out = append(out, token{kind: char, text: string(r), num: big.NewInt(int64(r)), pos: start})
		case strings.ContainsRune("()[]{},", c):
			add(symbol, take(1))
		case c == '_':
			add(symbol, take(1))
		case c == '.' && len(src) > 1 && startsField(src[1:]):
			take(1)
			name := take(while(0, func(c rune) bool { return unicode.IsLetter(c) || unicode.IsDigit(c) || c == '_' }))
			k := accessor
			if len(out) > 0 && !afterSpace {
				switch last := out[len(out)-1]; {
				case last.kind == lower || last.kind == field || last.kind == symbol && (last.text == ")" || last.text == "}"):
					k = field
				}
			}
			add(k, name)
		case strings.ContainsRune(symbolChars, c):
			s := take(while(0, func(c rune) bool { return strings.ContainsRune(symbolChars, c) }))
			next, _ := utf8.DecodeRuneInString(src)
			opens := afterSpace || len(out) > 0 && strings.Contains("([,", out[len(out)-1].text) && out[len(out)-1].kind == symbol
			if s == "-" && opens && src != "" && (next == '(' || unicode.IsLetter(next) || unicode.IsDigit(next)) {
				add(negate, s)
			} else {
				add(symbol, s)
			}
		default:
			fail(start, "I do not know what to do with the character %q.", c)
		}
		afterSpace = space
	}
	return append(out, token{kind: end, pos: pos})
}

// startsField says whether what follows a dot is the name of a field.
func startsField(s string) bool {
	c, _ := utf8.DecodeRuneInString(s)
	return unicode.IsLetter(c) && !unicode.IsUpper(c)
}

func escape(src string, at Pos, take func(int) string) rune {
	if len(src) > 1 {
		if i := strings.IndexByte(`nrt"\'`, src[1]); i >= 0 {
			take(2)
			return rune("\n\r\t\"\\'"[i])
		}
		if strings.HasPrefix(src, `\u{`) {
			if stop := strings.IndexByte(src, '}'); stop > 0 {
				n, err := strconv.ParseUint(src[3:stop], 16, 32)
				if err == nil && n <= unicode.MaxRune && utf8.ValidRune(rune(n)) {
					take(stop + 1)
					return rune(n)
				}
			}
		}
	}
	fail(at, "I do not know this escape. Use \\n, \\r, \\t, \\\", \\\\ or \\u{1F600}.")
	return 0
}
