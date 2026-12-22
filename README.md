# Earthling

A personal server whose whole state is one saved value, with its kernel, apps and
screens written in one small typed language modelled on Elm.

Built so far: steps 1 and 2 of 9, the core evaluator and a small compiler, and
part of step 3: type inference and records. Imports and the standard library are next.

- `docs/core.md`: exact definition of the core
- `core/`: values, saved form and evaluator
- `compiler/`: checks types and compiles the language to core
- `named/`: core with names, shared by the compiler and `coretext/`
- `coretext/`: a text format for hand-written core programs
- `cmd/core/`: runs one
- `cmd/earthling/`: `earthling eval <file.earth> <name>` shows the value and type of a
  definition

```
echo '((fn f (n) (match n (0 1) (else (mul n (f (sub n 1)))))) 20)' | go run ./cmd/core -
go test ./...
go test ./compiler -run xxx -fuzz FuzzCompile -fuzztime 30s -fuzzminimizetime 20x
```

Without `-fuzzminimizetime` the fuzzer can sit at 0 runs a second while it shrinks
an input, which looks like a hang.
