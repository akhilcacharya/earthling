package compiler

// coreTypes gives the core operations types, for the standard library alone to
// use as Core.name. cast changes only the type, so it must be used with care.
const coreTypes = `
div : Int -> Int -> Int
rem : Int -> Int -> Int
cmp : comparable -> comparable -> Order
shift : Int -> Int -> Int
and : Int -> Int -> Int
or : Int -> Int -> Int
xor : Int -> Int -> Int
length : Bytes -> Int
slice : Bytes -> Int -> Int -> Bytes
join : Bytes -> Bytes -> Bytes
read : Bytes -> Int -> Int
tonumber : Bytes -> Int
tobytes : Int -> Bytes
sha256 : Bytes -> Bytes
signpublic : Bytes -> Bytes
sign : Bytes -> Bytes -> Bytes
verify : Bytes -> Bytes -> Bytes -> Bool
shared : Bytes -> Bytes -> Maybe Bytes
seal : Bytes -> Bytes -> Bytes -> Bytes -> Bytes
open : Bytes -> Bytes -> Bytes -> Bytes -> Maybe Bytes
put : a -> Box a
get : Box a -> a
attempt : Int -> (() -> a) -> Result Int a
cast : a -> b
`
