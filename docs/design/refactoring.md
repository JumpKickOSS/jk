# Refactoring on exact facts: design (rename first)

2026-11-28, worker Z3. This is the design for task item 4 ("rename, verified"), written from how
the Java-only jk does its five refactorings (`plugins/graph`, MCP tools in
`server/engine/.../mcp/tools/CodeGraphTool.java:84-213`, `McpRenameCheck`). Paths below:
`G/` = `~/src/oss/jk-java/plugins/graph/src/main/java/cc/jumpkick/graph/` (the frozen Java-only jk; `plugins/graph`
is not in `packs/java/jvm`).

**Built (2026-11-28, worker A2, branch `refactor`): rename and safe delete**, in
`internal/refactor`, for Java and Go, behind the MCP `rename` and `delete` tools. How it differs
from the design below:
- The pack's rules are descriptor data (`graph.refactor`, `protocol.RefactorRules`: identifier,
  reserved words, companions, the kinds a file is named after, entry names, inert annotations,
  comment prefixes), not a `refactor/rules` method: the core needs no pack round trip.
- Before planning, the engine runs a build of the workspace with the test stage's step kinds
  skipped (`skipKinds`, now honoured by the Java planner): tests compiled, not run, so their
  facts are exact, as the old engine compiled tests first. The same build verifies after the edit.
- The proof is on the settled graph (`Plan.prove`): every renamed id has exactly the planned sites
  (columns moved by the edits before them on their line, a moved file under its new path), the
  old id none; a renamed type's members keep their use counts. A local (an anonymous class's
  method) keeps its id and is compared under it.
- A file of a built member without exact facts for its content refuses the plan; a file no build
  compiles (guard sources, templates) is a candidate. Text candidates (`RenameText`), prose
  (`RenameMentions`) and package renames are not built and are refused with that said; type moves
  are built for Go and Java (below) and refused for the other languages.
- The compile is a rename's or a move's whole proof (JK-03WWZ): either changes no behaviour the
  compiler does not see, so no test runs, and the answer ends its proof line with "Tests not run: a
  rename needs only the proof above; build() runs them." (`testsNotRun`, the one rule for rename,
  file and type moves, anchors and the MCP move). While uses matched by name only remain (the trial's
  candidates, a symbol's comments excepted), the tests that reach the change run under the 90 s
  deadline, and the answer gives their verdict and says why they ran; `check` runs
  them whatever remains. The tests that reach it (JK-11ZX1, `selectTests`) are the test containers
  the graph links to the renamed or re-parameterised declarations within two hops (a test that uses
  one, or uses a declaration whose body the change edited) and every test source it edited, passed
  as a selection; with none linked, the edited members' tests run whole and the answer says why.
  Past the deadline the answer's first line says the tests did not finish, with the call that runs
  them. They are not part of the proof (a test may be red for a reason the rename did not
  cause): a rename whose tests fail is kept, with their verdict. There is no guard run. Measured
  before: a rename of `StringUtils.isEmpty` on commons-lang took 92 s, of which 81 s were its 95,939
  tests, for what the 10 s compile had proven.
- A kept refactoring's answer shows its changed lines as they now read (`  path:line  text`, the
  line numbered as the file now reads) when they fit in 2,000 bytes, the tools/list a client naming
  build and code pays on every turn; past that, each file's line numbers (`editedLines`). An agent
  read the files a 13-edit rename changed again before building; a 96-edit one it searched once.
- A use the compiler did not bind (graded `inferred` or `ambiguous`) is a candidate even in a file
  with exact facts (the key of a TypeScript `"k" in o`, the new name a re-export gives, a dynamic Groovy call),
  never a planned edit, and the proof does not expect it (branch `tk-ts-exact`).
- **A use by name is edited only where the compiler points (`internal/refactor/trial.go`).** That a
  project compiles with an unrelated literal edited proves nothing of the literal, so the rename never
  takes the candidates to see whether they help. When the planned edits do not prove, it looks where the
  errors are: a candidate an error is at (its name, or the dot or quote before it; by line alone only
  when nothing else of the change is on the line) was refused by the compiler as it was, and is tried
  with the planned edits, alone. While the errors left point at another, it tries again with that one
  too. The result is kept when it proves; the answer names each site ("Edited by name only (N): …; the
  compiler pointed at each when …") and its closing line is "Left to check by hand", never "Nothing is
  left". Otherwise every file is restored and the refusal lists the candidates and how to choose them
  (`also`). Failing tests edit nothing and undo nothing: the rename is kept with their verdict and the
  candidates listed. A template's expression is a candidate like any other, whatever the value it is
  read off is named; an anchor's uses by name are too, and no compiler ever points at those. `delete`,
  `signature`, the moves and the pull up take no candidate at all. A cancelled run judged nothing and
  is not tried again. Errors of a build are placed by column only on a line of plain ASCII with no tab,
  which every compiler counts alike.
- **Strings and comments (JK-GNAZV, `internal/refactor/byname.go`).** Beside the uses the
  compiler bound, a rename of a type, a member of one or a function lists where text writes the old
  name as a use, apart from the uses matched by name: "In strings" (a string literal) and "In
  comments" (a comment or a document). What counts as a use is one rule for both: qualified as an
  agent writes it (`Owner.name`, `owner.name`, `Owner#name`, `#name` in the declaring file;
  `qualifiedBy`), a function's call (`name(…)`) or its package's qualifier (`shop.Reserve`), a
  type's name as a word; a member's name alone never is (it is too often an English word), nor the
  name inside a longer word, nor another name's member (`Journal.post` when `Ledger.post` is
  renamed). A string's call (`"Reserve(%d) = %v"`) is also a member's use. One segment of a longer
  dotted, dashed, slashed or underscored token is no use (`segment`: the key
  `inventory.reserve.max`, `reserve-timeout`, `docs/Inventory/x`), except a path to a file the
  rename itself moves, decided from the plan's moves, not the name (`movedPath`: its whole path or
  a tail holding its base name, with or without the extension), whose rename writes the file's new
  path. A path to another file holding the name is untouched, so a README naming
  `src/main/java/shop/Inventory.java` follows the type's rename and one naming another directory's
  `Inventory.java` stays as written. In a file that declares
  or uses another declaration of the name, an unqualified spelling is listed only inside a
  declaration whose compiler references use the renamed one and not the other (the test of
  `Inventory.Reserve`, not the one of `DockSchedule.Reserve`). Where a string is comes from the
  file's language, never a text scan: `syntactic.StringRanges` (go/scanner for Go, the tier's
  tree-sitter grammars for Java, TypeScript, TSX and JavaScript; a template's substitutions are
  code). Only a file whose text holds such a spelling outside the planned edits is read (on the
  ladder's 500-file rungs, even all 155 files holding `Inventory`: 36 ms for Java or TypeScript, 0.4
  ms for Go); a file whose language has no reader, or past 256 KiB for tree-sitter, is named in the
  closing line as not searched. Strings and comments are never taken by the trial and run no test
  while they remain: a string's text is the program's choice. `also=strings` (`comments`, ids,
  `all`) applies them; strings applied run the edited members' tests after the build, which say
  whether a test expected the old text, and never undo the edit. Each list stops at 40 ("the first
  40; more not listed"). With nothing left, the closing line says no string or comment writes the
  name as a use and names only what was not searched: names built at run time, files jk does not
  read (and those whose strings it does not parse). On the agent bench's Go rename (1 file) the
  answer had said "Not searched: strings", and the agent grepped, read past another type's
  `Reserve`, fixed a test's failure message with sed and ran `go test` itself: two or three turns,
  38k to 62k tokens. A candidate kept for a later `also` reads as the files do after the rename
  (`settled`): on a line the rename edited its columns move with the edits before it.
- TypeScript and JavaScript (branch `tk-ts-exact`, JK-QT4XD): the same engine on the TypeScript
  host's exact facts (`docs/design/typescript.md` section 8). The build after the edit runs the
  member's type-check on the host when it has one; where it has none, the proof also refuses an
  edited file the compiler read whole before the edit and reports problems in after it.
  `TestNodeTSRename`: an export through its re-exports, a namespace import and a JavaScript
  consumer (the importer's own names, a shadowing local and a string key stay); an interface
  method with its implementation (MCP); a default export; a property read by a string key, refused
  by the check without the key and kept with it, taken by name; the same refused by the facts with
  no type-check step; a `Pick` key, an exact use renamed with the calls.
- Move, pull up and extract interface are not built (the tools answer that they are not
  available, with the uses to edit by hand).
- **Change of parameters (branch `tk-change-signature`, `internal/refactor/signature.go`).** The
  `signature` tool and `jk code signature`: the new list in order, each item an old parameter (its
  name or position), a declaration under an old name (its calls pass what they passed), or
  `decl <- arg` with what every call passes, old names standing for what each call passed (a rest
  parameter's arguments joined by commas). Which declarations and calls change is the exact
  facts' answer: the family over `overrides` either way (refused when a member is outside the
  workspace, as a rename is), each declaration's name (overload signatures included, refused when
  they differ in count or names), and every bound use. Where the lists begin and end is not in the
  fragments and is read at the time of the change from the files it edits, by the syntactic
  tier's parsers (`syntactic.SignatureSyntax`: go/parser for Go, tree-sitter for TypeScript, TSX
  and JavaScript): a parse of each file touched, milliseconds each, rather than argument spans in
  every fragment of every build (no fragment format change) or a pack round trip. Lists are
  rewritten item by item so their layout stays (one per line, a trailing comma); a call inside
  another's argument is rewritten innermost first. Uses that are no call (a value, `.call`/`.apply`/
  `.bind`, a spread into fixed parameters, a tagged template, a use matched by name only) are not
  edited and are listed as not done; names in imports, exports, comments and type queries need no
  edit. The proof is the check build and, per family member and file, the same count of bound uses
  after; where a member has no type-check step, `checkedClean`. A failed proof restores every file
  and the refusal lists the not-done uses that may be why. On the agent bench's `ts1-signature`
  (typeorm, 38 calls in 8 files plus the declaration) it is one call: 6.2 s on a warm daemon, the
  task's hidden check passing. An item addresses an old parameter by its name, its position (`1`
  is the first), a destructured one also by its pattern (`{ maxAliasLength }`), and one written as
  its type alone (Go's `Put(context.Context, string)`) by the name the family's other declarations
  give it; a declaration retyping one is written at each declaration under that declaration's own
  name for it (`_`, `ctx`), and as its type alone in a list of types alone. Every refusal about the
  list lists the old parameters in order with how to keep each, and names the one a missing name
  most likely meant (`driver` for `{ maxAliasLength }: Driver`). Go files import what the new texts qualify (under the file's own name for
  the package, none in the package itself; in gofmt's place) and drop an import only the replaced
  texts used. Generated files (`// Code generated … DO NOT EDIT.`) declaring a type that has every
  method of an interface in the family, the method's parameter types written alike, are in the
  family though no fact links them (a mockery mock in a package that does not import the
  interface's); in a generated declaration a call passing exactly its old parameters and a function
  type of exactly its old types are rewritten too (mockery's `Called` and its `returnFunc`); the
  answer names every one of those files to regenerate for the rest (the expecter): past eight, the
  first eight and a count, every one in the answer's record. An address written with an
  import's name (`service_log.Service.LogAppend`) is read as the package's. On Woodpecker CI,
  `service_log.Service.LogAppend` gaining `now time.Time <- time.Now()` is one call: 7 declarations
  (two interfaces, one of types alone, four implementations, two of them mocks), 14 calls in 12
  files, `time` imported in 9, `go build` and `go vet` clean, 11.5 s on a warm daemon. Not built:
  a new parameter whose TypeScript type needs an import where it is declared, Java (its ids carry the parameter types, so the proof
  needs the old id to vanish and the new one to take every site), constructors, `@param` tags.
  A function whose family reaches a declaration outside the workspace is refused before any edit,
  naming what is outside, shortest name first (at most three and a count), with the `usages` of
  the address to change it by hand where that is meant: code outside that calls it through that
  type would stop calling it, and where the check is made only at run time nothing fails to build.
  For Go the facts relate a method to every interface with an exported name of the packages the
  workspace depends on (built for this platform), the standard library included, not only those
  its package imports (`T.MarshalJSON` to `encoding/json.Marshaler.MarshalJSON()`, `String` to
  `fmt.Stringer.String()`, in a package that imports neither). The Go pack's graph pass keeps each
  dependency's interfaces by its export data's identity and its module's name, version and
  replacement; it reads them from the closure it loads to type-check anyway, so on this
  repository the pass's wall time did not move and its peak heap stayed within its run-to-run
  spread (about 3%): 32 more of its methods are related to an interface outside it, with 941
  overrides edges against 909 and 657 implements against 622. A `rename` of such a method is
  refused alike, naming them, with the same `usages`. Not related: a dependency's interfaces with
  unexported names and those of its `internal` or `vendor` packages (export data keeps them only
  where the compiler needed them, so they would be related by chance; a library may still assert
  one at run time), an interface written in place in a type assertion (`errors.Is`'s `Is`), a call
  by name through reflection (`text/template`), a generic interface's instances, and a file only
  another platform builds; the pack's `implicitInterfaces` rule below stays for them.
- **The argument per call (JK-51V6Y, `internal/refactor/sigchoice.go`).** Each call passes what
  it sees, as an IDE's change signature does. `decl <- a else b else …` gives alternatives, the
  first whose names the call sees taken; a name is seen when it is the call's own (the receiver,
  parameters and results of the function around it, variables declared before it in its blocks;
  `syntactic.Call.Scope`, read by the same parse), a top-level name of its package or file, an
  import, a resolvable qualifier or a global of the language. A value is never chosen by its type
  alone: `ctx context.Context <- ctx` passes `ctx` only where the call sees `ctx`, never a
  function's `c context.Context` (another value of the type may mean something else, and would
  compile). When none is seen, the pack's placeholder for the type (`RefactorRules.Placeholders`; Go's `context.Context`
  is `context.TODO()`, the value Go documents for "not yet threaded") is passed and the answer
  lists those calls by function; a type with no placeholder refuses before any edit, naming the
  calls and the call to copy with `else` and the type's zero (`""`, `0`, `false`, `nil`, `null`,
  `[]`, `0n`, `Optional.empty()`, `new T[0]`). A type with no honest zero (a function type, a rest
  or varargs parameter, a boxed number, a class) gets `<expression>`, and a call stating it is
  refused, saying to write the value: jk never makes one up. Every refusal's `Try:` carries the
  asker's `propagate` and `uncalled=false` as given, and is a call that applies as written, asserted by
  asking with it in each language, except where only the asker can say the value: a new parameter given by its
  name alone is declared there with its argument's type (a literal's, `1L` a `long`, `1n` a
  `bigint`, or the old parameter's it passes), one given no argument keeps its name and is
  offered its type's zero; it is never dropped nor renamed after an old one. `x <- ...` keeps an
  old parameter as its calls passed it; for a new one the dots stand for nothing its calls passed,
  so it is refused, its `Try:` the form `decl <- <expression>`: no value is put in the asker's
  place. A stated value must read as one
  argument of the file's language (the syntactic layer parses it; `[...xs]` and `xs...` do): an
  elision an agent writes for "as it is" (`[...]`, `{...}`, `(...)`, `/* same */`: dots, brackets,
  space and comments only) is `<- ...`, so it keeps an old parameter as its calls passed it, said
  in the answer, and is refused for a new one; any other value that does not read is refused
  before any edit, saying so, its `Try:` the form with `<expression>`. Nothing is written into a
  call that does not parse. A template string's substitutions (`${site}`) are code: their names
  are read where the call is, so one a call does not see refuses as any unseen name does. A new parameter written without `<-` is
  its own name when the pack has a placeholder for its type. The answer says which calls got
  which (`Passed for ctx: c (stated) at 2 calls …; context.TODO() at 3 calls, where none of
  ctx, c is in scope (below)`). Several addresses (`a, b`) change in one call, one
  family each, the same list; `"..."` stands for the old parameters not named.

  `propagate` threads the parameter up, levels deep (`true` or `1` the direct callers, a number
  that many levels; a string, `0` or a negative is refused; CLI `--propagate` alone is one level,
  `--propagate=N` N; a number after a detached `--propagate` is refused with the attached form, as
  it reads as a level and as a parameter's position both). A function around a call that passed
  nothing for the parameter is given it (same item, `"..."` for its own parameters), and that call
  passes it, only when what the call would pass means the same in every caller: the first
  alternative stated, a literal by the syntax tree (`syntactic.Literal`: a number, a string or
  character with no substitution, a boolean, the language's null, a minus before a number), or
  the pack's placeholder. A literal written as a name a scope may declare (Go's `true`, `false`,
  `nil`: `syntactic.Shadowable`) threads only where no file holding a call of the function, nor a
  file of that file's directory and language, declares the name (`syntactic.DeclaresName`);
  otherwise the function is kept, "<file>, where it is called, declares a name true". Nothing
  else: no name (`this.tag`, `super.x()`, a constant, an enum member, JavaScript's `undefined`,
  which a scope may declare), no call (`Date.now()`), no `new` (`new(int)` in a loop is a fresh value per call), no
  composite, array or object literal, no template with a substitution. Such an argument is passed
  as written, exactly as without `propagate`, and its function keeps its parameters, named "its
  argument (…) is not a literal": threaded, its callers would mean their own. A later alternative
  (`"a" else "b"`, a call taking `"b"`) never makes a function threaded either: it is passed as
  written, the function named. A function given the parameter passes it only in its calls of the
  functions this change edits, never into another callee's parameter of the name. The new
  parameter's name is the argument only in a function this call threaded; elsewhere a `reason`
  in scope (a package variable, a local, a parameter of the name) is not taken for it, and a
  function that already declares or reads the name is not given it (it would shadow or capture),
  named: what a function names is read from its syntax tree (`syntactic.FuncNames`: its receiver,
  parameters and body; a string, regular expression, comment or JSX text names nothing, a
  template's substitution and an object's shorthand do; a member after a dot does not), and the
  proof holds the uses, in the files edited, of every declaration named as a new parameter, so a
  module variable whose read the parameter took over fails it. The target's own body gets the same
  reading: where it writes the new parameter's name as a value where no declaration of its own
  is in scope (`syntactic.UndeclaredUse`: a declaration counts only where its scope, as the
  grammar places it, holds the use; one in a nested block, closure or class does not cover a use
  outside it; a name whose scope the syntax does not place is a use, never a declaration: an
  assignment through a pattern, `[x] = arr` or `({ x } = o)`, and a loop's variable it does not
  declare, `for ({ x } of xs)`, assign a name declared elsewhere; a Java resource is seen by the try's
  body, not its `catch` or `finally`), the change is refused before any edit, saying what the use reads where jk knows:
  the compiler's reference at the use (a value read of any grade; a bound write, but not at a
  shorthand property, where the write is the property it sets), else the syntax tree's binder
  (`syntactic.NameBinder`: an import, a field, a top-level declaration, an enclosing function's
  local), a declaration of the same package in a sibling file, or a global the language declares;
  otherwise that jk cannot tell. It never goes ahead on the ground that the use named nothing: no
  pack's facts record an unresolved name by place, so that is never proven. Known refusals the
  syntax could avoid, left as they are because each costs a refusal, never a wrong edit: a `var`
  read before its declaration in the function (hoisted, its scope taken from the declaration on);
  a `let` or `const` read before its declaration (the temporal dead zone: the outer name is not
  what it reads either); a Java pattern variable (`o instanceof String reason`), whose scope is not
  placed; a Go composite literal's key (`T{reason: 1}`), read as a use. The count of the
  namesakes' uses stays as the second guard. A function nothing in the
  workspace calls (its callers are outside: an exported function, a runtime's method by name) is
  threaded like any other, inner calls included (`uncalled`, true by default, applies with
  `propagate` only), and the answer names every one right after what it changed: "Outside
  callers must change: N functions nothing in the workspace calls now take …: …. Code outside the workspace, or
  a framework that calls them by reflection or by name, must pass it; nothing in the workspace
  checks those calls. To keep their parameters instead, ask with uncalled=false." Past eight they
  are counted by directory there, each named in the answer's record. `uncalled=false` (CLI
  `--uncalled=false`) keeps them, passing what was stated, named on a line of their own. A reason
  a function cannot take the parameter at all (below) comes first: one kept for it is named with
  it, never as kept by `uncalled=false`. Kept whatever is asked, each named with why in the first
  answer (never capped): a method, called in the workspace or not, in a language whose types
  implement interfaces without naming them (the pack's `implicitInterfaces`: Go, whose
  `encoding/json`, `fmt` and others check `MarshalJSON`, `String`, `Error`, `ServeHTTP` only at run
  time, and whose facts relate a method to the named interfaces of the workspace and its
  dependencies but not to one written in place in a type assertion or a call by name through
  reflection), which may satisfy one the facts cannot rule out (plain functions thread as ever); a function that takes a variable number of arguments (a parameter after the rest cannot
  be passed); one whose body reads `arguments`, which counts what a call passes; one whose file
  does not see a type of the new parameter as written (no type is written where it does not
  resolve); one in a file whose calls no type checker binds (the pack's `looseCalls`: JavaScript,
  where a call through an untyped value is not in the facts); one a call of which passes nothing
  for an optional or defaulted parameter before the new one; one whose family has a member outside
  the workspace (an override of a library interface; a family threads only when every member is
  in it, all changed together), an entry
  point by the pack's `Entry` patterns (main, init, Test*) or an annotation from outside the
  workspace that the pack does not call inert, a function used as a value, generated files. A
  call inside a function literal (a goroutine, a callback: its signature is its caller's) keeps
  the placeholder and does not stop its function's threading. One function that cannot be
  threaded (a refusal of its own: its file not read, a use only by name) is kept and named; the
  rest of its level is threaded. Each function is given it once, so a cycle ends; where the
  levels end with callers left that could take it, the answer names them all and says that a
  higher `propagate` reaches them. One call threads at most 1,000 functions: each level plans the change
  again with the functions it adds, so the cost is the functions times the levels (a thousand
  callers one level up plan in 0.1 s, a chain 500 deep in 4 s, 1,000 deep in 15 s), and a
  change past it is better asked in parts, each proven; past it nothing is edited and the
  refusal gives the counts and the call with the levels that fit. Each round honours a cancel.
  A list that states no new parameter (a declaration with what calls pass) is refused with
  propagate, offering the call without it. A parameter the list states as new that the target
  declares already, by that name and type at that place (a hand edit made first), keeps its
  declaration, and the target is not said changed; a call passing nothing there is given what was
  stated, and threading proceeds from those calls only; a call passing anything is left exactly as
  it is and is no reason to thread (nothing is inferred from an argument's text about what an
  earlier call did). The same call asked again therefore edits nothing. The same name with another
  type or at another place is refused before any edit, saying which (unless the argument reads the
  old parameter, which redeclares it). A workspace that does not
  compile (a parameter read in a body before it is declared, calls lacking one declared by hand)
  gives no exact facts to plan from, so that refusal stays, naming this route and the call. What
  lies past the levels asked is neither kept nor threaded: its calls pass what was stated, as
  asked, and only those that could take the parameter are named, with a plain clause that a
  higher `propagate` reaches them and no call: an answer never hands over a ready call that goes
  past what was asked (with `propagate`, a placeholder call's function either was threaded, is
  past the levels or was kept, named, so the call that gives such functions the parameter is
  offered only without it, where the placeholder is the parameter not yet passed). Never as what
  is left either (an answer with nothing else to edit is refused naming them). A list that drops a
  parameter the calls passed as their function's own parameter of the name (a threading undone at
  the target alone) says how many functions still declare it and pass it, and leaves them as
  what is left: jk has no undo of a threading. An answer
  that kept a function ends `Left:`, never `Nothing is left`: one entry per kind, saying plainly
  how many functions still pass what was stated (the value itself, such as `"auto"`), why they
  kept their parameters, and what would change that, if anything can (an edit by hand for one
  passing its own value, a rename for one already using the name; nothing for a runner's or an
  outside override's), with no call. The uncalled ones kept as `uncalled=false` asked are not
  left. A refusal keeps the list of the functions kept. The card and the `code` skill page say to
  change the parameters before editing the body, then use them: a body edited first does not
  build, and a workspace that does not build gives no exact facts.
  The kept line tells those whose calls pass what was stated from those whose calls pass their
  own (an argument passed as written, their own value); a refusal says what would be kept. A
  refusal past the 1,000 functions offers a call that differs from the one refused: fewer levels,
  or at the first level the change without threading, the callers then threaded in parts by
  address lists, worded from what the asker set. Where a call sees
  no name of the argument and threading was asked, the refusal says that a later alternative is
  passed as written and threads nothing, and its `Try:` keeps the asker's value first, then the
  type's zero (`why else ""`, else `why else <expression>`), propagate and uncalled=false as asked: a
  call that sees the name passes it, one that does not passes the zero, each function keeping its
  parameters; to thread, the asker states a literal first.
  The answer names every function threaded and kept and every edited file (grouped by
  directory past a screen); on the agent bench's ladder every direct caller of
  `Inventory.reserve` takes `reason`, 75 functions in 90 files, one call. A function given the
  parameter passes it in place of the placeholder only where the placeholder is, whole, the
  argument of a call of a function this change changes, found by its syntax node: a string's
  text, another function's argument and a function literal's calls are left as they are.
  The proof is the check build (every dependent package compiled, no test run) and the graph after
  it: every file the compiler read whole before, tests too, it reads whole again, with the uses it
  had;
  `check` also runs the edited members' tests within 90 s, cancelled past it with what proves
  nothing said. A change of parameters may change behaviour, but no sound selection of the tests
  it reaches exists yet (the graph's impact knows no resource or name a test reads at run time), so
  without `check` the proof line ends "Tests not run: a change of parameters may change behaviour;
  build() runs them." The answer ends `Nothing is left: … Not searched: …` (with propagate,
  `Nothing is left in the workspace`, callers outside it of the threaded functions too) or `Left: …`
  (placeholder calls in functions that could take the parameter; generated files to
  regenerate). Rejected: propagating by default (it rewrites handlers' and RPC methods'
  contracts the compiler accepts but a runtime calls by name); inferring interface
  assignability without types (`*gin.Context` passed for `context.Context` is the stated
  alternative's choice, proven by the compiler). On Woodpecker's wp-logstore-ctx (four methods of
  `log.Service`, `store.Store` with them, two implementations, two mockery mocks) it is one call,
  `address="log.Service.LogFind, log.Service.LogAppend, log.Service.LogDelete,
  log.Service.StepFinished"`, `params=["ctx context.Context <- ctx else c", "..."]`, `propagate`:
  30 declarations and 46 calls in 14 files, 6.2 s on a warm daemon, the signatures the
  reference's; the bench's check passes once the three bodies that use the context (the addon
  client's `call` and the datastore's `Context(ctx)`) are written by hand.

**A file moved (branch `tk-rename-file`, JK-QX0RM, `internal/refactor/movefile.go`).** `rename`
of a `file:` address moves the file (agents ask for a move this way; no verb or card of its own).
The target is a path from the workspace root ending in the file's extension (a bare name keeps the
directory); a target ending in a separator, or naming a directory, keeps the name; where the pack
keeps a directory per namespace (`fileMoves.namespace`, the separator of its names: `/` for Go's
import paths, `.` for Java's packages), a namespace's name is that namespace's directory, read off
the moved file's own namespace (its name's last parts are the directories the file's ends with;
the parts before, a module's path, start every name, and a name without them is refused).
Anything else is refused with the forms that work: an extension-less target once took the file's
extension, so `example.com/shop/stock` made `example.com/shop/stock.go`. A directory moves with everything under it where its pack moves directories. What a move means is
the pack's (`RefactorRules.fileMoves`): the node pack's exact tier answers the edits
(`graph/extract` with `moves`; `packs/node/tshost/move.cjs`): TypeScript's own
`getEditsForFileRename` over the warm program of the member's project, its references and the
moved file's nearest project, which rewrites every specifier resolving to the file (imports,
exports, `import()`, `require`, type-only, triple-slash, `paths` aliases kept as aliases), the
moved file's own, and a tsconfig's `files`/`include`/`paths`; each importer's specifier keeps its
extension or its lack of one; components' script blocks (`*.vue`) and the importers of a moved
component are rewritten the same way, each specifier resolved as the compiler resolves it. The Go
pack keeps the name's meaning (`_test`, a `_GOOS`/`_GOARCH` constraint, a leading `_` or `.`);
within its directory a file moves with no edit, to another its every declaration moves to that
package (`internal/gopack/gomove`, below). The edits
and the move are written with an undo record and proven, or every file is restored. Where the
pack proves changes (see "A pack's proof" below), a move is proven as a rename is, and also every
import of every file resolves to the module it did before (the moved file at its new path): a file
shadowing a directory's index, or taking a `paths` alias's import, is refuted. A move whose edits
are all inside string literals (its specifiers) checks again only the changed files: every import
resolving as before, every name binds as before. Where it cannot tell,
the member's check build proves it, as a rename's; a failed build restores every file unless the
project failed the same way without the move (`internal/refactor/before.go`: the errors the edits add). The old path's other spellings in the workspace's files (documents,
configuration strings, from the root or from the file's directory, with or without the
extension) are candidates, applied with `also`. On the agent bench's `ts1-move` (typeorm,
`src/util/DateUtils.ts` to `src/util/date/DateUtils.ts`): one call, 31 edits in 31 files, the
project type-checks after; 2.1 s on a warm daemon (the edits 0.2 s, the host's proof 1.8 s: 13,429
imports re-resolved, the 31 changed files type-checked), where the member's check build took
15.8 s of a 19.3 s call (1,428 of 3,587 files checked again, the moved module's importers changing
shape) and a cold `tsc --noEmit` takes 16 s. Not built: a move between members, a native TypeScript (7) compiler,
a member with no tsconfig.json or jsconfig.json, Go directory moves.

**A pack's proof (JK-TYQ90; `internal/refactor/prove.go`, `packs/node/tshost/proof.cjs`).** A
pack whose rules say `proves` is asked, once a rename's, a signature change's or a move's edits are
written, whether they hold (`graph/extract` with `prove`, the change's edits and moves), in place
of the check build, where the build would cover one member and the pack is that member's and the
symbol's language's. The node pack's TypeScript host compares the program of the tree before the
change with the program after it, the second made from the first as the next check would make it.
For a change of edits only (a rename, a signature change) the tree before is the disk with the
edits undone, made from the program the host last made (only the edited files are parsed again),
or afresh when it holds none: a host ended while idle, or one that gave its programs back to a
memory lease, proves the next change in one cold program instead of a cold check build. For a move
the tree before is the program the host made when it said what the move edits. It answers:

- *unknown* when it holds no program from before a move, or the program after differs from the one
  before by anything but the change (a file changed since, a file that came or went), or a file
  the change touched is in none of the member's programs; also for the native TypeScript (7)
  compiler;
- *refuted* when a file the change can reach has an error it did not have before (an error is the
  same before and after by its code and line, the lines the change's own edits moved mapped back),
  or, for a move, an import resolves to another module than it did;
- *proven* otherwise.

The files a change can reach are the changed files and every file importing a file whose
declaration signature changed, or whose declaration file names a file the change reached
(`noteShapes`, the same walk that tells the exact pass what to read again). A file outside that set
reads nothing the change made: what a module offers its importers is its declaration file and what
that names. Where the walk cannot follow (a changed script, declaration file, module augmentation or
`declare global`; a compiler without the builder's signatures) every file of the program is checked
again. The set is checked by the compiler itself, file by file, as `tsc --noEmit` does (a file with no
error after needs no reading of the tree before; the tree before's errors are read only in a file
that has some), so the proof
holds what the project's type-check would say of the edited tree relative to the tree before; a
project with no type-check step is type-checked all the same. After the pack's proof, the graph's
check runs as after a build (the compiler's references are the planned ones). Proven: the change is
kept, with no build (tests as after a build: only while uses matched by name only remain, or asked). Refuted: every file is restored, and the host takes back its
programs of the tree before, so an attempt with a use its errors point at is proven from them too.
Unknown: the check build proves it, as without the pack.

What it costs is what a narrow check costs (typeorm, the agent bench's changes, a warm daemon, two
rounds each, 2026-12-14): the bench's signature change of `DriverUtils.buildAlias` reaches 92 of
3,296 files, and the call takes 2.0 s (2.3–6.2 s proven by the check build); the bench's rename of
`ColumnMetadata.getEntityValue` changes the declaration file of a class most files read, so its
proof checks 2,294 files again (5.1 s of a 7.2 s call, against 7.7–7.8 s by the build), close to
the whole project's check. `tsc --noEmit` passes after both. On a host ended before the call the
proof makes the tree before in one cold program (the signature's proof 2.9 s), but the call is no
faster than the build's (8.9–10.4 s either way): the graph's pass after the edits, on a host that
kept no facts, reads every file again. A proof sound for a rename without checking (every reference renamed,
the names unique) does not hold in TypeScript: a template literal type builds a property's name
from pieces no reference names.

**Its cost on jk's own tree (2026-12-11, JK-9A06T; `e2e/BENCH.md`, "Branch `tk-rename-loss`").** A
wide rename on a just-built tree (tests not compiled) is two builds on two chains: the first
compiles the tests of the members whose test sources spell the names (critical path: the fixture
chain, then the largest member's test compile), the check build recompiles the main chain the
edits change, then those tests incrementally. Nothing between them is worth more than the
refresh's link (~1.5 s): applying the first build's reports while it runs only moved the apply
(0.5 s) and kept jkd above 200 MiB longer. A faster rename needs faster compiles (fixtures built by
`build -S`; the second a small compile pays for a fresh processor loader and `ct.sym`), or test
facts already exact when it is asked (the background test compile of a graph-active workspace).

**A type moved to another package (branch `tk-go-move`, JK-FVD9J, `internal/refactor/movetype.go`,
`internal/gopack/gomove`).** `rename` of a type to a qualified name in another package
(`jk code rename inventory.Inventory stock.Inventory`) moves it where its pack's rules say
`typeMoves`; elsewhere it is refused as before. The core asks the pack (`graph/extract` with
`moveType`) and writes its answer, edits by line plus files moved whole, written new and deleted,
with an undo record, proven by a build of every member it touched, restored when that fails; the
pack's notes (what moved with the type) lead the answer. A `move` of a type answers with that
rename. The Go pack reads the module's packages and tests from source with go/types, as this
platform and the member's tags build them, and answers both this and a file moved to another
directory (`rename file:`): the type with its methods (from any file of its package) and its
constructors (`New`, `New<Type>` returning it) moves to `<dir>/<snake_case>.go`, or its file moves
whole when it holds nothing else; the new package is an existing one the qualifier names (an
import path, a directory from the module root, or a package name), else a new directory beside the
old package. Every use is requalified (a qualifier naming the old package names the new one, an
unqualified use in the old package or its internal tests gains one, a use in the new package loses
it), the moved code's own uses of the old package are qualified, each touched file's imports added
and dropped (an alias where the package's name is taken in that file), gofmt's layout, a moved
file's package doc renamed, doc links rewritten, a file left with nothing deleted. Refused, with a
`Try:` line, before anything is written: an unexported name used across the new boundary, an unkeyed
literal of a moved struct with unexported fields, an import cycle (named), a name the new package
declares already, a file this platform does not build naming what moves, cgo, a method in a test
file or a generated file, a moved file's `//go:embed` or `//go:generate` line, a type file under a
build constraint (moved whole by `rename file:` instead), a rename with the move, a directory the
go command ignores, another module, a package main to import.

The Java pack answers the same call, and a Java file moved to another package's directory
(`rename file:`), from javac (branch `tk-java-move`, `packs/java/jvm/server/pack-host/…/pack/TypeMoves.java`). Its exact facts come
with its compiles, so its descriptor lists `graph/extract` without the exact tier: jkd sends it a
refactoring's questions only (`Workspace.AskPacks`) and runs no pass on it. The workspace's Java
sources are read (a project's output directory skipped), and those that could name what moves are
attributed: the moved file, every source of the old package (a package-private use need not spell
the name), every source spelling a moved name; the rest are on the source path, the libraries the
members' last compiles in the host read on the class path (`CompileClasspaths`; none before a
compile, and the analysis reads the sources alone). A short qualifier is the one package of the
workspace ending in it, else a package beside the old one. The file moves to the new package's
directory under its own source root (main stays main, test stays test), nested types with it. Each
reference javac resolved is edited as Java scopes it: the package declaration; a single-type,
on-demand or static import naming the type, a nested type or a member, changed, or dropped where it
now names its file's own package; an import added where a simple name reached the type through its
old package or an on-demand import of it; the package of a qualified name; a Javadoc link,
qualified where no import holds it; an import of the type a simple name meant where the new
package would shadow it (a file of the new package, or the moved file) or an on-demand import of it
would make it ambiguous; the moved file's imports of the old package's types it used by their
simple names, and its imports of the new package's dropped; an on-demand import of an old package
the move empties; module-info's `exports` and `opens` of the old package following the type (moved
when the old package empties, else joined by the new one's) and its `uses` and `provides` naming it
anew. An import goes in order among the single-type imports. Refused, with a `Try:` line, before
anything is written: a package-private (or, from no subclass, protected) type or member the move
would cut from its uses, either way; an override across the move of a package-private method,
which would stop overriding with no error; a file of more than one top-level type (`rename file:`
moves them all); a nested type; the default package; a name or a package the new package already
holds; a package of another member (a split package); a generated source, moved or edited; a
Kotlin, Groovy or Scala source naming the type; two module-info directives of the two packages to
different modules; a rename with the move. A file move keeps its file name (the public type's) and
package-info and module-info stay where they are.

The pack also answers the moved name's other spellings (`spellings`: `a.b.Foo` and `a/b/Foo`, old
and new); the core lists each left in the workspace's files after the move (a string, a properties
file, a resource path, at a name's boundaries) as a candidate, applied with `also` as a rename's
are.

## Puns: one name for a property and its value

A shorthand property (`{ origin }`: the object's property `origin`, set to the value `origin`) and
a shorthand pattern (`const { origin } = o`: the property read into the local it declares) are one
name for two. A rename, an anchor's included, that reaches such a name writes the two apart, so
the one not renamed keeps its name: the value's rename gives `{ origin: source }`, the property's
`{ start: origin }`, both at once `{ start }`; written as `origin` alone, the value's rename would
rename the object's property too, silently wherever nothing types the object. Which names are puns,
and how the grammar writes the two apart, is the syntactic package's (`syntactic.ReadPuns`, its
table of node kinds beside the separator; the Go and Java grammars have none); the rename decides
only which of the two it renames: a type's member (a field, a property, a method) is the
property, anything else the value. The proof expects the new name where it now begins. Where a
syntax error surrounds the name, or the parse failed, whether it is a pun is unknown and it is never
rewritten: a planned edit there refuses the rename before anything is written, a use matched by
name only is not taken and is named under `Left as they are`. The TypeScript host reports both
names of each form exactly: at `{ origin }` the value read and the contextual type's property set,
at `const { origin } = o` the local declared and the property of `o`'s type read (graded inferred
in a JavaScript file nothing checks); an object literal's own property at `{ origin }` is declared
there as a property, so renaming it is the property side (`{ start: origin }`). A member `move` lists a use at a pun as a hazard instead of
qualifying it; `signature` edits parameter and argument lists only, never a name at a use.

## What the old engine does

**Tool shapes.** Every tool takes `dir`; there is no dry run.
- `rename(address, to, also, check=true)`. `address` is `Type.method`, `Type.method(int,String)`
  for one overload, `Type.field`, `Type` or `a.pkg`. A qualified `to` on a type moves it.
  - The answer gives counts by kind, then each edited file with its lines.
  - Uses it did not edit are listed as candidates `c1…` (graded must, bound, declared,
    inferred), and hazards as `h1…`. `also=c1,c3|declared|all` applies candidates later.
  - Asking the same rename again says "Already renamed".
- `delete(address, kind)`: refuses while anything uses the symbol, and lists the uses.
- `move(address, to, via)`, `pull_up(address, to)`, and
  `extract_interface(address, to, methods, switch=true)`.

**Rename pipeline** (`G/RenameOp`, `GraphRename`, `SymbolRename`, `PackageMove`).
1. Compile what is stale, tests included. A source edited since the last build refuses
   the rename.
2. Resolve the target from class-file facts. A method's family is every override up and down
   the hierarchy that shares the descriptor (`GraphRename.family`, :795): renaming an
   interface method renames every implementation, and the reverse. It refuses a clash in a
   related class, `@Override` of a method outside the workspace, and Object's methods.
3. Edit positions come first from javac's `.refs` spans (`ReferenceIndex.rename`). These are
   used only while the file's digest matches and every span still spells the old name.
   - If not, a token search is accepted only where its counts equal the class-file call counts.
   - Anything left is a candidate, not an edit.
   - Javadoc `j` spans are edited too. Comments and documents that can only mean the symbol are
     rewritten; the rest are listed (`RenameMentions`).
4. Fields bring their accessors (`getX`/`isX`/`setX`, the record accessor), each with its own
   family.
   - Strings, templates, config keys, SQL and JPQL become candidates (`RenameText`).
   - JPA columns, JSON names and the serialized form are hazards.
5. Types rename their file when it is named after them. Packages move their directories and
   rewrite package lines, imports and `module-info`. They refuse package-private access across
   the new line.
6. **Verify** (`RenameStore`, `RenameProof`, `RenameCheck`).
   - Undo is written before any file is touched: blobs plus a `restore/delete/unmove` manifest
     under `target/graph/rename/undo`.
   - Then the files are written, along with a proof file listing the modules touched and the
     old symbol's references at their expected new lines.
   - Those modules are compiled, main and tests. The proof holds when javac gives the new
     symbol exactly the old one's references and the old symbol none. A failed compile or a
     failed proof applies the undo.
   - `McpRenameCheck` then runs the edited modules' tests and guard, and lists candidates
     nobody applied, so the answer never says done while a use must still change.

**The other four.** Each checks hazards first and writes nothing when one applies.
- Safe delete (`SafeDelete`) looks for uses, overrides either way, anchors, framework
  annotations, `main` and reflection strings. It removes the declaration with its annotations
  and Javadoc.
- Move (`MoveMember`, `MoveHazards`, `MoveImports`) cuts and reindents the member, requalifies
  its uses and fixes imports.
- Instance move routes through a field or parameter of the target type.
- Pull up requires a superclass and adds `@Override` to sibling subclasses.
- Extract interface writes the interface and adds `implements` and `@Override`. It retypes a
  variable only when every use calls an interface method.

## Design for jkd

The neutral core (Go, `internal/refactor`, new) owns the plan, the edits, undo, the proof and
the answer. The pack owns what only the language knows.

**Facts it needs, all present now.**
- Exact spans of every name: the `jk:graph` report for Java, `gograph` for Go.
- Symbol ids with overload disambiguators.
- `overrides` edges, transitively for Java.
- `write`/`read`/`call` relations.
- A file digest per fragment: a rename refuses a file whose current digest is not the one
  its exact facts were read from ("edited since the last build", as the old engine says).

**Plan.** `Plan(address, to) → Edits`.
1. Resolve with `query.Resolve` (signatures pick an overload).
2. The family is the closure over `overrides` edges, both directions, within the workspace. A
   member of the family outside it (a library method) refuses the rename.
3. The edits are every occurrence edge to a family member whose span spells the old name,
   replaced at its byte span, plus the declarations' name spans.
4. Clash checks run on the graph: another declaration of the new name under the same parent,
   or in a supertype or subtype of the family's owners.
5. Mentions graded inferred or ambiguous become candidates `c1…`, never edits.
6. Anchors and strings: the old engine's `RenameText` rules are Java's. They move to the pack
   as a `refactor/candidates` hook later; rename ships without them, and says so in the answer.
   (Built in the core instead: strings and comments, "Strings and comments" above.)

**What the pack supplies** (a new pack method `refactor/rules`, Java and Go answer from their
packs):
- Companion renames: accessors and record components for Java, nothing for Go.
- A file rename when the file is named after a type.
- Package moves (directories, package lines, imports).
- Whether a name is legal.
None of this is in the core: the core never names a getter.

**Apply and verify.**
1. One writer makes every change of a refactoring (`internal/refactor/writer.go`). It compares
   each file with the bytes the plan read and refuses, naming the file, when one changed, is
   read-only, is a symbolic link, or a new path is taken. It keeps the text of each file and a
   manifest under `<state>/undo-<time>/`, writes every new text beside its place, all synced, and
   only then renames each over its file, compared once more. An undo leaves a file someone wrote
   since and names it; the texts before the write then stay in `<state>/kept-<time>/` (the newest
   20). A jkd killed on the way leaves the manifest, and the next refactoring of the workspace puts
   the files back before it starts, or, where one changed since, touches none and says so. The
   refactorings of one workspace take turns, across the daemons of a home; other workspaces' run
   beside them.
2. Recompile the members whose files changed and their dependents, through the ordinary job
   pipeline (`job/submit` with those members, kind `build`, tests compiled). This is what the
   build already does, so the action cache keeps it cheap.
3. Proof: after the build, the next `jk:graph` reports (Java) or the exact pass (Go) give the
   new symbol's occurrences. They must be exactly the planned spans. If the build fails or the
   proof differs, the undo is applied and the answer says why.
4. With `check` set, the edited members' tests run (the build tool's `test` kind with
   `members`), as `McpRenameCheck` does. There is no guard lane in jkd yet.

**MCP surface.** `rename(address, to, also, check, dir)`, the old tool's name and shape. The
card is already in `internal/mcp/tools/code.go:695`; it is hidden behind `NoRefactor` until a
backend exists (`internal/mcp/tools/backends.go`). The answer follows the old text: counts,
edited files with lines, candidates, then "Checked by JumpKick: build passed, N tests passed".

**Locals.** The Java report declares locals as `local <n>` symbols with spans, and the Go pass
does the same. A local rename needs only that file and its member's compile.

**Order of work.** First rename of a method, field, type or local, for Java and Go. Then
safe delete, which is the same family and uses with a refusal instead of edits. Then move and
pull up, which need the pack's rules for a body's extent and imports. Extract interface comes
last.

**Not decided.** Renames inside generated sources (the facts skip files outside the
workspace). Rename across a library boundary is refused, as the old engine does.
