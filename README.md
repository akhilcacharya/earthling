# Earthling

A personal server whose whole state is one saved value. Its kernel, apps and screens
are written in one small typed language modelled on Elm. Only the runtime and the
first compiler are in Go.

Built: steps 1 to 8 of the spec's 9. Step 9, a compiler written in its own language,
is left out on purpose.

## Try it

```
go build -o bin/earthling ./cmd/earthling
bin/earthling init mynode
bin/earthling run mynode --peers :7000
```

Open the link it prints. Then, in another terminal:

```
bin/earthling install mynode demo/Notes.earth
bin/earthling install mynode demo/Guestbook.earth \
  --grant Timers --grant WebServe --grant "WebFetch localhost" --grant "Talk network"
bin/earthling install mynode apps/Network.earth \
  --grant PeerLink --grant Timers
```

An app can do only what its grants allow. Other commands: `upgrade`, `remove`,
`replace-kernel`, `set-budget`, `status`, `link` (a new sign-in link), and, with the
node stopped, `replay` (rebuild the state from the log and compare) and `sweep`
(delete saved data that nothing needs).

A node's folder holds its secret keys, unencrypted. Keep it private.

## Connect two nodes

Run both with `--peers :7000` and install the network app in each. Then, in its
screen:

1. On the node that others can reach (a server, or a machine whose router passes UDP
   port 7000 on to it), save its address, such as `203.0.113.5:7000`, and press "Make
   an invitation".
2. On the other node, paste the invitation and press "Accept". It needs no address and
   no change to its router.

If neither can be reached, connect both to a third node that can. There, press "Pass
packets on between my peers"; on the other two, "Use as my relay". An invitation then
works between them. The relay cannot read what it passes on, and is left out once the
two can reach each other through their routers.

"Make a recovery key" gives a text to keep somewhere else. Whoever pastes it into a new
node takes over the name of the old one, with its peers but not its other data. If
someone steals a node's keys, this also takes the name back.

## What is where

- `docs/core.md`: exact definition of the core
- `core/`: values, saved form and evaluator
- `compiler/`: checks types and compiles the language to core
- `named/`: core with names, shared by the compiler and `coretext/`
- `coretext/`, `cmd/core/`: a text format for hand-written core programs, and a way to run one
- `std/`: the standard library, the kernel (`Kernel.earth`) and what it and the
  runtime say to each other (`Driver.earth`)
- `node/`: the runtime: log, store, clock, web server, peers
- `web/`: the browser page. `bun install && bun run build` writes it to `node/page`,
  which is part of the program
- `apps/`: the network app, its keys and its Noise handshake
- `demo/`: notes, the guestbook and its later versions, and the acceptance test
- `cmd/earthling/`: the command

## Tests

```
go test ./...                          # everything; about 5 minutes, for ./demo
go test -short ./...                   # with 500 guestbook entries in place of 10,000
go test -count=1 -v ./demo             # the guestbook's 19 checks, with times
go test -count=1 -v ./demo -run Real   # nodes behind routers on bad lines; Linux only
go test ./compiler -run xxx -fuzz FuzzCompile -fuzztime 30s -fuzzminimizetime 20x
```

The demo test needs port 9000 free, as the guestbook fetches its banner from there.
Use `-count=1` after changing `cmd/`, which Go does not know the test depends on.

Without `-fuzzminimizetime` the fuzzer can sit at 0 runs a second while it shrinks an
input, which looks like a hang.
