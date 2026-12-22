# Earthling

A personal server whose whole state is one saved value, with its kernel, apps and
screens written in one small typed language modelled on Elm.

Built so far: step 1 of 9, the core evaluator.

- `docs/core.md`: exact definition of the core
- `core/`: values, saved form and evaluator
- `coretext/`: a text format for hand-written core programs
- `cmd/core/`: runs one

```
echo '((fn f (n) (match n (0 1) (else (mul n (f (sub n 1)))))) 20)' | go run ./cmd/core -
go test ./...
```
