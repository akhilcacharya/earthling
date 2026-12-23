# How Earthling works


## What it is

Earthling is a personal server for people who already know each other. You run a node, install small apps on it, and connect it to your friends' nodes.

Three things make it different from an ordinary server:

- **Its whole state is one saved value.** Every app, every entry and the kernel itself live in it. There is no separate database to set up, and a crash loses nothing that was accepted.
- **An app is a page of text.** It is written in a small typed language modelled on Elm, and your node compiles it when you install it.
- **An app can reach only what you allow.** It starts with no access to the clock, the web, your friends or your other apps. You grant each one by name.

The idea of one saved state, a log and a tiny fixed core comes from Urbit. Earthling has the same goal and makes different choices: a name costs nothing, there are no ranks, and permissions are enforced from the start.

## Try it

You need Go and the repository. This makes a node and starts it:

```sh
go build -o bin/earthling ./cmd/earthling
bin/earthling init mynode
bin/earthling run mynode --peers :7000
```

Open the link it prints; it works once, and `earthling link mynode` makes another. In a second terminal, install an app:

```sh
bin/earthling install mynode demo/Notes.earth
```

It appears in the page at once. Now change a word in `demo/Notes.earth` and swap the new version in while the node runs:

```sh
bin/earthling upgrade mynode notes demo/Notes.earth
```

Your notes are still there. To see the replay, stop the node with Ctrl-C and run `bin/earthling replay mynode`. It should end with "matches the snapshot".

The node's folder holds its secret keys, unencrypted. Keep it private.

## What happens when you click

A click becomes an event, the event is written to disk, and only then does your app see it.

```mermaid
flowchart LR
  A["<b>1. An event</b><br>a click, a timer, a web request<br>or a packet from a friend"] --> B["<b>2. The log</b><br>the event is on disk before<br>anything else happens"]
  B --> C["<b>3. The kernel</b><br>finds the app it is for and<br>gives it a limited budget"]
  C --> D["<b>4. The app</b><br>returns its new state and a<br>list of things it wants done"]
  D --> E["<b>5. The kernel again</b><br>refuses anything the app has<br>no grant for"]
  E --> F["<b>6. The runtime</b><br>updates your page,<br>sends a packet, waits"]
  F -- "answers come back as new events" --> A
```

Steps 3 to 5 are pure calculation: the same event on the same state always gives the same answer. That has three useful results:

- **A crash is harmless.** Kill the process at any moment and start it again. It loads its last snapshot, runs the events logged since, and is back where it was.
- **A damaged log is not the end.** If the disk itself went wrong, the node says which event is damaged. `earthling repair` cuts the log off before it and keeps what it cut in a file beside it.
- **You can check it.** `earthling replay` runs the whole log and compares the result with the saved state, down to one hash.
- **A runaway app stops.** Work is counted in units, not seconds. An app that loops forever uses up its share, that one event is dropped, and everything else carries on.

The browser page is a fixed program that draws whatever the node sends it and reports your clicks back. An app never sends it any code.

## What an app may do

A new app can keep its own state and draw its own page, and nothing else. Everything beyond that needs a grant, given when you install it with `--grant`.

| Grant | Lets the app |
| --- | --- |
| `Timers` | Ask to be woken at a time |
| `WebServe` | Answer visitors at its own address on your node |
| `WebFetch example.com` | Fetch from the hosts you name, and no others. A public name that leads to an address in your home is refused |
| `Talk network` | Send messages to one other app; naming the network app means your friends |
| `PeerLink` | Send and receive raw packets; only the network app needs it |
| `Console` | Read lines typed in the terminal and print there |
| `Admin` | Install, upgrade and remove apps by itself |
| `GiveApps` | Put an app forward for you to decide on; only Give needs it |

An app without the grant can still ask. The kernel refuses, and the refusal shows on your screen.

Upgrades are all or nothing. The new version must be able to read the old version's saved state, or the kernel keeps the old one and says why. The kernel can itself be replaced the same way, while it runs.

This does not depend on how much an app holds. A `BigDict` is always in its saved form, so the new version takes it over as it is and reads each old entry when it needs it. The kernel tries about a thousand entries, spread over the table, before it accepts the new version.

A removed app leaves its data behind until you purge it. `install --restore` picks it up again.

**The limit:** a grant controls what an app can reach, not how much disk it fills. Install apps from people you know.

## Writing an app

An app has five parts. If you know Elm, you know most of it already.

| Part | What it is |
| --- | --- |
| `init` | The state a new copy starts with |
| `incoming` | Which outside events it wants to hear, such as a timer or a friend's message |
| `update` | Takes a message and the state; returns the new state and a list of effects |
| `view` | Draws the state as a page |
| `codec` | How to save the state. `Codec.auto` has the compiler work it out |

Here is the heart of the notes app, `demo/Notes.earth`:

```elm
type Msg
    = DraftChanged String
    | SaveClicked
    | DeleteClicked Int

update : Context -> Msg -> Model -> ( Model, List Effect )
update context msg model =
    case msg of
        DraftChanged text ->
            ( { model | draft = text }, [] )

        SaveClicked ->
            let
                note =
                    { id = model.nextId, text = model.draft, at = context.time }
            in
            ( { model
                | notes = note :: model.notes
                , draft = ""
                , nextId = model.nextId + 1
              }
            , []
            )

        DeleteClicked id ->
            ( { model | notes = List.filter (isNot id) model.notes }, [] )
```

There is no database call and no save button in the code. The new state is the save.

### Saving

`codec = Codec.auto` covers nearly every type: records, your own types, lists, dictionaries, and types that hold themselves. You do not list any fields. A type with a function in it cannot be saved, and the compiler says so.

When a new version of an app gets a new field, the saved data does not have it. Say what to start from:

```elm
codec = Codec.autoFrom init
```

A saved field that is missing is then taken from `init`. This works for the fields of that one record. For a record inside a list, give that record its own codec, as here for an entry that can now be pinned:

```elm
entryCodec : Codec Entry
entryCodec =
    Codec.autoFrom { id = Bytes.empty, name = "", text = "", at = 0, pinned = False }
```

You do not have to mention `entryCodec` anywhere else. The compiler uses a codec that you wrote for exactly that type wherever the type turns up. It must have a type annotation, and be in the same file or in one that is imported.

If you rename a field, `Codec.autoFrom` refuses the old data rather than lose it, and the upgrade does not happen. Say what became of the old name:

```elm
codec =
    Codec.autoFrom init
        |> Codec.renamed "text" "words"
        |> Codec.without [ "colour" ]
```

With `Codec.auto` a missing field always refuses the upgrade, but a saved field that the app no longer has is dropped without a word.

### Several files

One file is one module, and its name is its path from the folder of the main file: `Garden/Plant.earth` starts with `module Garden.Plant exposing (Plant, water)`, and others write `import Garden.Plant`. A file may not have the name of a standard module, such as `List`.

You build and install the main file, and the rest comes along. Someone you give the app to gets all the files, and can read them, but only if they come to less than 40 kB together.

Two differences from Elm trip people up. Numbers are whole only, of any size: there are no decimals. And no function can take "any record with a name field": its type must list every field.

## What the compiler does

Your node, or the `earthling` command, turns the text of an app into something it can run. First it checks every line. A mistake stops it, and it says where and what in a sentence:

```
Notes.earth:44:43: The right side of `+` is `String`, but it should be `Int`.
Notes.earth:32:5: This does not cover every possibility. For example, nothing here fits: DeleteClicked _
```

If an upgrade fails like this, the old version keeps running.

What comes out is the **core**, a much smaller language with nine kinds of expression and 27 built-in operations. The kernel and every app end up as core. Here is a function, and what it becomes:

```elm
factorial : Int -> Int
factorial n =
    if n == 1 then
        1

    else
        n * factorial (n - 1)
```

```
function, 1 argument
  match
    op equal
      var 0
      lit 1
    case tag 1          -- True
      lit 1
    case tag 0          -- False
      op mul
        var 0           -- n
        call
          var 1         -- factorial itself
          op sub
            var 0
            lit 1
```

Before saving, the compiler makes the result smaller. It puts small functions in where they are called, works out what it can in advance, and leaves out what is not used. The guestbook takes about 40% fewer steps for it, so it is faster and uses less of its budget.

This function is saved as 49 bytes, named by their hash. A node on any machine that runs the core gets the same answer from them, at the same cost.

## How two nodes talk

A node's name is a key it makes for itself, free. You connect two nodes by passing one invitation between people.

1. Install the network app in both: `earthling install mynode apps/Network.earth --grant PeerLink --grant Timers`.
2. On the node others can reach, open the network app, save its address and press "Make an invitation".
3. Send that text to your friend however you like. They paste it and press "Accept".

If neither node can be reached from outside, a third friend's node can introduce them. That friend presses "Pass packets on between my peers", and the other two press "Use as my relay".

```mermaid
flowchart TB
  R["<b>A friend's node</b><br>has an address others can reach;<br>passes on packets it cannot read"]
  A["<b>Ana's node</b><br>behind a home router"] <-- "first, through the relay" --> R
  R <-- "first, through the relay" --> B["<b>Ben's node</b><br>behind a home router"]
  A <== "then directly, if both routers allow it" ==> B
```

**Messages arrive once and in order.** If your friend's node is off, yours keeps the message and tries again until it is back. Everything is encrypted between the two nodes, and the relay sees only who is talking to whom.

**Keys can change.** "Make a recovery key" gives you a text to keep somewhere safe. Paste it into a new node and your friends follow you there, even if someone stole the old key. It brings back your name and your friends, not your other data.

The whole of this is one ordinary app, `apps/Network.earth`. The runtime only moves packets.

## Five apps that show what this makes easy

Each is one file in `apps/`, and each does something that is awkward when a company's server sits in the middle.

| App | What it does | What it shows | Grants |
| --- | --- | --- | --- |
| Potluck | Guests claim dishes from a plain web page | Only one person needs a node; guests need a link | `WebServe` |
| Shopping | One list on two nodes, changed by either at any time | Neither side is in charge, and both end up with the same list after being apart | `Talk network` |
| Tab | Who owes whom | A line counts only when both agree, and a check word shows that both sides match | `Talk network` |
| Sealed | A question you both answer before either sees the other's | A changed copy of the app that cheats is caught by the other node | `Talk network` |
| Give | Hands an app to a friend | The kernel shows what the app asks for, and you can cross lines out | `GiveApps`, `Talk network` |

**Shopping has no network code of its own.** It is written as if for one person. Its last line, `app = Together.together rules`, makes it shared. Any app with plain rules can use the same library.

**Sealed uses a lock, not trust.** Ana's node sends a hash of her answer first, then the answer once Ben has given his. Ben's node checks that the two fit. It cannot force Ana to open her answer, only show that she did not.

**Give sends source, not a program.** Your node builds the app itself, so what runs is what you could read. The copy has no link back to the giver: it works when they are gone, and you can pass it on.

To try the cheat: `earthling upgrade mynode sealed demo/cheat/Sealed.earth`, then press "Cheat" on a locked question.

## Next to Urbit

Same goal, different choices. Urbit had the central idea first and has run it for years, with working relays, hosting and a mobile app. Earthling is new and experimental.

|  | Urbit | Earthling |
| --- | --- | --- |
| Names | [Five ranks](https://docs.urbit.org/urbit-id/what-is-urbit-id); the lowest, comets, are free | One kind, free: a key your node makes |
| What an app can reach | Permissions are [being worked on; for now](https://urbit.org/blog/this-month-in-urbit-november-2026) apps "can access and modify state on your ship" | Only what you granted |
| Meeting strangers | A public network you can join and explore | None: you know only people you exchanged an invitation with |

**One big difference is how it reads.** Here is the function from above in Hoon, Urbit's language, as [its own course](https://docs.urbit.org/build-on-urbit/hoon-school/f-cores) writes it:

```
|=  n=@ud
|-
?:  =(n 1)
  1
%+  mul
  n
%=  $
  n  (dec n)
==
```

Hoon uses pairs of symbols where most languages use words. Its makers [say](https://docs.urbit.org/hoon/why-hoon) that "you only have to learn it once, and then it's not hard to read". Earthling uses words, so that more people can follow it on the first day.

|  | Urbit | Earthling |
| --- | --- | --- |
| Types do not fit | [`nest-fail`](https://docs.urbit.org/hoon/hoon-errors) and the place; it prints the types if you add `~!` | A sentence with the place, what it found and what it should be |
| Your server | ship | node |
| A program you install | agent | app |
| Something that takes input and gives a result | gate | function |
| A piece of data | noun | value |
| The core | [12 opcodes](https://docs.urbit.org/hoon/why-hoon) | 9 kinds of expression, 27 operations |

The last line is the price: Urbit's core is smaller.

Urbit's price on names is a deliberate brake on spam. Earthling has no answer to spam from strangers, because it does not let strangers in.

## How it was tested

- **The guestbook demo:** 19 checks on real processes, including 10,000 entries, killing the node while it is saving, upgrades, and a replay to the same hash.
- **Bad networks:** four nodes with real network stacks on one Linux machine, behind home-style routers, on lines that lose 1 packet in 10. They meet through a relay, switch to a direct path, and survive a cut line, a crash and a changed address.
- **Hostile friends:** each app was attacked with forged, repeated, lost and oversized messages, and with double clicks. The serious faults this found are fixed and have tests; a few small ones remain.
- **Two evaluators:** a fast one runs your apps, and a simple one settles what is right. The fast one remembers what functions gave, so a screen with one new row does not work out all the others again. Random programs run on both and have to give the same value, cost and halt. `earthling replay --plain` checks your own node's history the same way.
- **The optimizer:** each of its rules runs alone, and all of them together, on thousands of random programs. The result has to be the same as without them, including how a program halts. Only running out of budget may differ, since programs take fewer steps.

`go test ./...` runs all of it.

## What it does not do yet

- **It has not run between two homes over the open internet.** The network test is the closest so far.
- **Keys are stored unencrypted** in the node's folder. This is a choice for now.
- **Web pages are plain http.** For guests outside your home, put the node behind something that adds https and forwards to it.
- **Speed is modest:** about 1,000 guestbook entries a second on a desktop computer. A message between nodes can hold about 60 kB.
- **Apps are text only,** with no images or files, and the shared apps are for two people at a time.
- **An old backup is not safe to run beside the original.** Restore one only if the original is gone.

The exact rules of the core are in `docs/core.md`, and the README says what is in each folder.
