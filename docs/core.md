# Earthling core, version 2

The core is the frozen part of Earthling. This page fills in the core section of
the main spec exactly enough to write a second evaluator. Points marked **(new)**
settle something the main spec leaves open.

Any change here that can give another result, or another cost, makes a new version. A
node keeps the version it runs on in its file `version`, with the state in which that
version took over. **(new)**

| Version | Changed |
| --- | --- |
| 1 | the first |
| 2 | copying many values at once, and signatures, cost more |

## Values

| Kind | Holds |
| --- | --- |
| Number | A whole number of any size |
| Bytes | A run of bytes |
| Tagged | A tag from 0 to 2^32-1 and zero or more fields |
| Function | A group of bodies, which one this is, captured values, arguments so far |
| Box | The SHA-256 hash of a stored value |

Fixed tags: `False` 0, `True` 1. `LT` 0, `EQ` 1, `GT` 2. `Just` 0, `Nothing` 1.
`Ok` 0, `Err` 1. Unit is tag 0 with no fields.

## Expressions

| # | Form | Parts |
| --- | --- | --- |
| 0 | lit | a Number, Bytes or Box value |
| 1 | var | index; 0 is the most recently bound |
| 2 | let | value, body; the body has one more variable |
| 3 | letrec | captures, members, body; the body has one more variable per member |
| 4 | fn | captures, one member |
| 5 | call | function, one or more arguments |
| 6 | tag | tag, fields |
| 7 | match | subject, cases, optional fallback |
| 8 | op | operation number, arguments |

A Box is allowed in `lit` so code can refer to a stored function **(new)**.

A *member* is an argument count (at least 1) and a body. Captures are variable
indexes read where the function is made. Inside a body the variables are, oldest
first: the captures, every member of the group, then the arguments. A `fn` is a
group of one, so it can call itself. **(new)** Functions therefore never contain
themselves, and every value has a finite encoding.

A tag case gives a tag and a field count, and fits only if both agree. It binds
the fields in order, the last being index 0. A number case fits an equal Number.
The first case that fits is used, then the fallback, which fits any kind of value.
With no fallback the match halts. So a match with no cases always halts.

## Calls

The function is worked out first, then the arguments left to right. With too few
arguments the result is a function holding them. With too many, the result of the
call is applied to the rest **(new)**. A call in tail position keeps no frame.

## Cost

- Starting any expression: 1.
- Each new value: 1. New values are the result of `tag` and `fn`, each member of a
  `letrec`, and the function made by a call with too few arguments.
- Copying many values at once: 1 for each 8, rounded down. That is for the captures of
  a `fn` or `letrec`, the arguments a function already holds when a call still gives it
  too few, the fields a case takes from a value, and, on entering a function's body, its
  captures, the members of its group and the arguments it already held. **(new)**
- `signpublic`, `sign`, `verify` and `shared`: 1000 each, before anything else about
  the operation but its first 1. **(new)**
- Each operation: 1, then its arguments are checked, then 1 per 64 bytes handled,
  rounded up. All of it is charged before the work is done.

Bytes handled **(new)**. The size of a Number is its shortest big-endian length.

| Operation | Bytes handled |
| --- | --- |
| multiply, divide, remainder | a + b + a*b/8, rounded down |
| shift | size of the number, plus n/8 rounded down when shifting left by n |
| slice | length of the result |
| length, read | 0 |
| cmp, equal | 64 for each pair of values visited, plus the smaller size of each pair of Numbers or Bytes |
| put, get | length of the saved form |
| attempt | 0 |
| all others | total size of the Number and Bytes arguments |

`cmp` and `equal` visit pairs depth first, left to right, and stop at the first
difference. For each pair they check the kinds, then charge for that pair, rounded
up.

## Halting

| Reason | When |
| --- | --- |
| 0 | the budget is passed |
| 1 | no case fits |
| 2 | wrong kind of value |
| 3 | right kind, impossible value, such as dividing by zero |

`attempt budget f` calls `f` with unit and gives `Ok result` or `Err reason`, the
reason being a Number. Work inside also counts against every budget outside it.
When a charge does not fit, the budget with the least left fails, the innermost if
several are equal, however large the charge. Running out costs exactly the budget
that failed. Other halts are caught by the nearest
`attempt` and cost what was spent. A negative budget counts as 0. **(new)**

A box missing from the store is not a halt. It is a fault in the machine, no
`attempt` catches it, and the step must not be recorded as failed. **(new)**

## Operations

| # | Name | Arguments | Result |
| --- | --- | --- | --- |
| 0 | add | a b | |
| 1 | sub | a b | |
| 2 | mul | a b | |
| 3 | div | a b | rounds down; halts on zero |
| 4 | rem | a b | a - b * div a b |
| 5 | cmp | a b | LT, EQ, GT for any two values of one kind; see below |
| 6 | shift | a n | left for positive n, right rounding down for negative |
| 7 | and | a b | as endless two's complement |
| 8 | or | a b | |
| 9 | xor | a b | |
| 10 | length | bytes | |
| 11 | slice | bytes start end | halts outside 0 <= start <= end <= length |
| 12 | join | a b | |
| 13 | read | bytes index | Number 0 to 255; halts out of range |
| 14 | tonumber | bytes | unsigned big-endian |
| 15 | tobytes | number | shortest big-endian; halts if negative |
| 16 | equal | a b | Bool; halts on a Function or on two different kinds |
| 17 | sha256 | bytes | |
| 18 | signpublic | secret | Ed25519; the secret is a 32-byte seed |
| 19 | sign | secret message | |
| 20 | verify | public message signature | Bool; False for wrong lengths |
| 21 | shared | secret public | X25519, Maybe; Nothing if the result is all zero |
| 22 | seal | key nonce extra plain | ChaCha20-Poly1305, 12-byte nonce |
| 23 | open | key nonce extra sealed | Maybe |
| 24 | put | value | Box |
| 25 | get | box | |
| 26 | attempt | budget function | Result |

`cmp` orders Numbers by size, Bytes byte by byte, and Tagged values by tag, then
field count, then fields in order. Lists and tuples so order as they do in Elm. It
halts on a Function or a Box. One operation covers every kind because code that
works on any comparable type cannot know which kind it has. **(new)**

Secrets, X25519 public values, keys and nonces of the wrong length halt with
reason 3. The X25519 public value of a secret is `shared` with the base point, 9.

## Saved form

Counts, lengths, tags and indexes are unsigned LEB128, shortest form only, below
2^32. Any other encoding, and any trailing byte, is rejected.

| Kind | Encoding |
| --- | --- |
| Number | `0`, sign (0, or 1 if negative), length, shortest big-endian bytes |
| Bytes | `1`, length, bytes |
| Tagged | `2`, tag, field count, fields |
| Function | `3`, member count, members, index, capture count, applied count, captures, applied |
| Box | `4`, 32-byte hash |

The Function row extends the main spec, which allows for only one body **(new)**.

Expressions **(new)** are the form number then the parts in the order above. Each
list is a count then its items. A member is its argument count then its body. A
case is `0`, tag, field count, body, or `1`, Number value, body. The fallback is
`0`, or `1` then a body. Decoding checks that every variable is in scope, every
operation exists with the right argument count, every group index is valid, that
applied arguments are fewer than the argument count, and that expressions nest at
most 10,000 deep.

## Memory

The budget is the only limit on memory. A program can hold roughly 100 bytes per
unit, so the budget should be set with the machine's memory in mind.
