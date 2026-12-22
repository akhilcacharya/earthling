// Package apps holds the apps that come with Earthling.
package apps

import (
	"bytes"
	"crypto/rand"
	"os"
	"testing"

	"github.com/flynn/noise"

	"github.com/akhilcacharya/earthling/compiler"
	"github.com/akhilcacharya/earthling/core"
)

type program struct {
	t  *testing.T
	p  *compiler.Program
	ev core.Evaluator
}

func load(t *testing.T, path string) *program {
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	p, err := compiler.CompileWith(string(src), func(name string) (string, bool) {
		src, err := os.ReadFile(name + ".earth")
		return string(src), err == nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return &program{t: t, p: p, ev: core.Evaluator{New: p.Boxes}}
}

// call runs a function that gives a Maybe, and returns the fields inside Just.
func (p *program) call(name string, args ...core.Value) []core.Value {
	p.t.Helper()
	f, err := p.ev.Open(p.p.Definitions[name].Hash)
	if err != nil {
		p.t.Fatal(err)
	}
	v, _, err := p.ev.Apply(f, args, 10_000_000)
	if err != nil {
		p.t.Fatalf("%s: %v", name, err)
	}
	maybe := v.(*core.Tagged)
	if maybe.Tag == 1 {
		return nil
	}
	return maybe.Fields[0].(*core.Tagged).Fields
}

func random(t *testing.T) []byte {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}

func raw(v core.Value) []byte { return []byte(v.(core.Bytes)) }

// The other side of each handshake is an independent Go implementation of Noise.
func TestNoiseAgainstFlynn(t *testing.T) {
	p := load(t, "Noise.earth")
	suite := noise.NewCipherSuite(noise.DH25519, noise.CipherChaChaPoly, noise.HashSHA256)
	prologue := []byte("earthling 1")
	ours, theirs := random(t), random(t)
	ourKey, _ := noise.DH25519.GenerateKeypair(bytes.NewReader(ours))
	theirKey, _ := noise.DH25519.GenerateKeypair(bytes.NewReader(theirs))
	check := func(what string, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
	}
	same := func(what string, got, want []byte) {
		t.Helper()
		if !bytes.Equal(got, want) {
			t.Fatalf("%s: got %x, want %x", what, got, want)
		}
	}
	// exchange checks that a key pair of ours matches a cipher of theirs.
	exchange := func(keys core.Value, send, receive *noise.CipherState) {
		t.Helper()
		k := keys.(*core.Tagged).Fields // receive, send
		a, b := send.UnsafeKey(), receive.UnsafeKey()
		same("our receiving key", raw(k[0]), a[:])
		same("our sending key", raw(k[1]), b[:])
	}

	// We start.
	hs, err := noise.NewHandshakeState(noise.Config{CipherSuite: suite, Pattern: noise.HandshakeIK, Prologue: prologue, StaticKeypair: theirKey})
	check("new responder", err)
	out := p.call("begin", core.Bytes(prologue), core.Bytes(random(t)), core.Bytes(ours), core.Bytes(theirKey.Public), core.Bytes("hello"))
	got, _, _, err := hs.ReadMessage(nil, raw(out[0]))
	check("they read our first message", err)
	same("payload", got, []byte("hello"))
	same("our key", hs.PeerStatic(), ourKey.Public)
	reply, cs1, cs2, err := hs.WriteMessage(nil, []byte("welcome"))
	check("they answer", err)
	end := p.call("finish", out[1], core.Bytes(ours), core.Bytes(reply))
	if end == nil {
		t.Fatal("we cannot read their answer")
	}
	same("payload", raw(end[0]), []byte("welcome"))
	exchange(end[1], cs2, cs1)

	// They start.
	hs, err = noise.NewHandshakeState(noise.Config{CipherSuite: suite, Pattern: noise.HandshakeIK, Prologue: prologue, StaticKeypair: theirKey, PeerStatic: ourKey.Public, Initiator: true})
	check("new initiator", err)
	first, _, _, err := hs.WriteMessage(nil, []byte("knock"))
	check("they start", err)
	read := p.call("receive", core.Bytes(prologue), core.Bytes(ours), core.Bytes(first))
	if read == nil {
		t.Fatal("we cannot read their first message")
	}
	same("payload", raw(read[1]), []byte("knock")) // ephemeral, payload, static, sym
	same("their key", raw(read[2]), theirKey.Public)
	answer := p.call("answer", core.Tag(0, read...), core.Bytes(random(t)), core.Bytes("come in"))
	got, cs1, cs2, err = hs.ReadMessage(nil, raw(answer[0]))
	check("they read our answer", err)
	same("payload", got, []byte("come in"))
	exchange(answer[1], cs1, cs2)

	// Changing any byte must be noticed.
	for i := range first {
		first[i] ^= 1
		if p.call("receive", core.Bytes(prologue), core.Bytes(ours), core.Bytes(first)) != nil {
			t.Errorf("a change to byte %d went unnoticed", i)
		}
		first[i] ^= 1
	}
	for n := range len(first) {
		if p.call("receive", core.Bytes(prologue), core.Bytes(ours), core.Bytes(first[:n])) != nil {
			t.Errorf("a message cut to %d bytes was accepted", n)
		}
	}
}

func TestNetworkIsAnApp(t *testing.T) {
	if s := load(t, "Network.earth").p.Stamps["app"]; s != "app 1" {
		t.Errorf("the stamp is %s", s)
	}
}
