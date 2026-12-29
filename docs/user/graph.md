# The code graph

jkd keeps a graph of the workspace: declarations, references between them, files, and anchors.
`jk code` asks it from a shell; the MCP tools ask the same graph ([mcp.md](mcp.md)).

## Questions

| Shell | MCP | Answers |
|---|---|---|
| `jk code usages X` (`-t` transitive, `-L` max hops) | `usages(address=X)` | Every use of a symbol or anchor, and whether that list is complete |
| `jk code find 'Glob*'` (`-t` kind, `-p` visibility, `-E` extends, `-I` implements, `-A` annotated) | `find`\* | Declarations whose name matches a glob. `-E` and `-I` take every type below the one named, at any depth, and with a member's name or `-t method` the members of those types; a class is extended, an interface implemented |
| `jk code read X` (`--view content\|structure\|headline`, `--budget`) | `read`\* | A symbol's source instead of the whole file, ending with the file's `sha` |
| `jk code query "…"` (`--budget`) | `query`\* | A question answered from the graph in a token budget |
| `jk code outline <file>` | | A file's declarations and the anchors it names |
| `jk code impact X` (`--hops`) | | What depends, transitively, on symbols or files |
| `jk code status` (`--refresh`) | | The graph: files, tiers, last index and refresh |

\* off the default MCP tool list; `skill(tool=…)` is its card and says how to run it.

A type no code uses may still be named in a string (`Class.forName("shop.Inventory")`, a message):
its usages list those places in the workspace's code, which nothing checks. Configuration files are
not searched for them.

A usages answer past its budget (2,000 tokens unless `--budget` / `token_budget` says) lists every
file first, each with its count of sites and their lines while they fit, main sources before tests,
then who uses it where while that fits; its first line says what was left out and the call that
gives all of it. The counts in its head are always the whole answer's, and `-O jsonl` emits every
site.

Addresses: `Type.method` (`pkg.Type.method` when two packages declare it), `Type.field`, `Type`,
`a.pkg`, a symbol id, `file:<path>` for the anchors a file names, or an anchor such as `env:NAME`,
`config:key`, `image:ghcr.io/acme/shop`, `port:8080`, `service:db` or `job:build`.

## Tiers

Every fact has a tier:

- **syntactic**: from a parser. It exists for broken code and with no toolchain. Go is parsed with
  `go/parser`; Java, TypeScript, TSX and JavaScript with a pure-Go tree-sitter
  (`internal/graph/extract/syntactic`).
- **exact**: from the language's own type checker, when the code compiles. For a file it replaces
  the syntactic facts. Go's come from `go/packages`; Java's from the compile the build already
  runs.
- **outline**: below syntactic, for the files every repository has that are no code. A file
  format's scanner (`internal/graph/extract/outline`) records declarations and structure with
  their line ranges, and no references. It reads YAML and JSON (as Kubernetes manifests, compose
  files, Helm charts, values and templates, OpenAPI documents, GitHub Actions and GitLab CI
  workflows and forge templates when they are one; any other file by its keys), container build
  files, shell scripts, Makefiles, Markdown, protobuf, Terraform/HCL, CODEOWNERS, TOML and
  properties. The environment and configuration scanners are of this tier too. A scanner reads
  the first 1 MiB of a file, 2,000 declarations and 200 at one level; past those the rest is a gap
  and the file is not read whole. The walk enters `.github` and `.gitlab` for them, and no other
  hidden directory. SQL is the SQL harness's ([sql.md](sql.md)).

Each answer says its tier: `exact`, `syntactic`, `outline` or `mixed`, from the files it rests on. An answer
never waits more than about a second for the exact tier; it says which passes are still running
and when to ask again.

Each edge also has a grade: `bound` (a compiler bound it), `declared` (read from syntax),
`inferred` (a name matched) or `ambiguous` (a name matched several candidates). Inferred and
ambiguous lines are marked.

Dynamic Groovy dispatches a call on an untyped receiver at run time, by name. Such a call is bound
only when the compiled code proves the receiver's run-time class and the method: a class literal's
static call, `new T()`, a local assigned once from one, or a `final` field written once from one
(only its own class's constructor or initializer can write it, and Groovy refuses any other write).
A field that is not `final` (a `def` property, `private` or not) is only a lead: any code that
gets hold of the object may write it through the generated setter or by name (`holder.pub = x`,
`holder.@pub = x`, a map constructor), from another member's compile as readily as from its own,
and Groovy reaches a `private` field by name too. A call on such a field is listed as `inferred`,
and the completeness line counts it with the others: "N calls are dynamic Groovy (resolved at run
time)". A metaclass change (`Publisher.metaClass.send = …`), a category or reflection is outside
what any compiled code shows; a call on a proven class is bound to that class's method regardless,
as Java's calls are.

A property dynamic Groovy reads or writes (`b.code`, `b.code = x`, `list*.code`, `b.@code`,
`new Part(code: x)`) follows the same rules, as a use of the accessor that runs and of the property's
field; the line then counts "uses" in place of "calls". When a use is on a value whose type is not
known and more declarations have the name than an answer lists, it is listed under none of them:
every answer about one says it is not complete and where the use is, and `jk code delete` refuses.

A map made an object (`[code: 'x'] as Part`, `Part p = [code: 'x']`, `new Part(m)`) writes the
properties its keys name, or, where the code does not show the keys, may write every property the
class can write: each is listed as `inferred`. A property whose name is made at run time
(`b."$name"`, `b."get$name"`) may be any whose name starts as the code says. On a value whose type
the code shows, each such property of the type is listed as `inferred`, and an answer about a
subtype's says it is not complete. On a value of any type, the answer about every such property
says so and where the use is ("1 use by a name made at run time may be of it"), except about code
that no member uses together with the use's: the two run in no program together, and that answer
stays complete. This is told once a build has read what every member uses. Classes compiled without
`invokedynamic` are read as those with it.

## Completeness

An answer's second line says whether it is complete. It says `Complete` only when a type checker
read every file that could hold a use and every edge counted is bound or declared. Otherwise it
says why not: files not read (and why), files with only syntactic or only outline facts, files not
read whole (a parse stopped early, or the type checker reported problems), name-matched lines. A
complete answer is final: there is no need to grep to check it.

Every answer also counts the text files no answer searched, by why: no extractor reads their kind,
they are over the size bound, or (for a question about uses) only the outline tier read them,
which records no references. These do not withhold complete from an answer about code. The
outline, anchors or read of a file the graph did not read says so ("Not complete: … was not read
by the graph (why)") rather than answering as if it were empty.

**Code in files jk does not read.** A Svelte or an Astro component, an MDX page and the scripts of an HTML
page can use TypeScript and JavaScript, and no extractor reads the code in them (a `.vue` component is read). jk finds
such files by what they hold (an import of a quoted module, a `<script>`), not by a list of extensions, and searches their
code for the name asked about, or for the path of the file. Each line found may be a use, so the
answer is "Not complete: 2 lines in files whose code jk does not read name it and may use it:
src/routes/+page.svelte:3,14" (`elsewhere` in `-O jsonl`), never "Nothing uses it". `jk code delete` refuses such a name; a
rename or a change of parameters keeps its edits and ends with "Left to check by hand: …" or "Left: …"; a move lists the lines. Text
does not count: a paragraph, a comment, a fenced sample, a code span, a README.

**Go files outside the walk.** The graph reads every Go file that the go command compiles for the
project's packages and tests. That includes a package below `testdata`, or in a directory whose name
starts with `_` or `.`, once something imports it, and a file `.gitignore` names (generated code, a
generated `_test.go`). `rename` edits those too, and says which of the files edited are ignored, since
what generates them would write the old name again. A file below `testdata` that nothing imports is
not read, because broken code is often kept there on purpose: where it writes the name asked about, the answer names it
under `Not searched`, and a rename or a delete says `Not read: …`, never "Nothing is left". A
compiled file that is a symbolic link is not read either, and the answer is then not complete.

A method may be called through an interface its type never names, so an answer about one also says
what it implements or overrides. An interface of the workspace is named with the uses through it, at
every level up; one that nothing calls is still named ("No use found, but it implements …"), as a type
without the method no longer satisfies it, which a check at run time does not report. For one declared
outside the workspace (`json.Marshaler`, `fmt.Stringer`, a library's callback) the answer is not
complete, since no file here shows its calls: "Not complete: it implements or overrides
encoding/json.Marshaler.MarshalJSON(), declared outside the workspace: …". `jk code delete` and
`rename` refuse such a method.

- **Go**: every type is compared with every interface of the workspace and its dependencies, by method
  names and signatures: generic interfaces (a type parameter stands for any type that fits
  throughout), constraints, interfaces written in place (`x.(interface{ Close() error })`) or inside a
  function, and those a dependency keeps to itself (`errors.Is` asks for `interface{ Is(error) bool }`).
  A relation means "may satisfy", not that a value is ever passed. A type defined from another
  (`type Cache a.Store`) has its methods and fields: a call through `Cache`, or through a type
  defined from it or embedding it, is a use of what `Store` declares.
- **Java, Kotlin and Groovy**: a method is related to every one it overrides, at any level up,
  `Object`'s `toString`, `equals` and `hashCode` among them.
- **TypeScript and JavaScript**: a class or an interface is related to what its `implements` and
  `extends` name, properties, accessors and parameter properties included. `toString`, `valueOf`,
  `toJSON` and `then`, which the language calls, count as overrides of the library's. Where a type has
  every member that another one asks for, and names it nowhere, a used member of that other type makes
  the answer not complete.

A declaration can also be used where its name is not written (Go and TypeScript):

| Used by | The answer |
|---|---|
| Go: a member an embedded field promotes, a field set by its place (`P{1, 2}`), a field of a type a value is converted to or from | A use, with how it is made: `a.go:16 (a member reached through it)`. `-O jsonl` has it as `how` |
| A constant's place: Go's `iota` and an expression the next constants repeat, an enum member with no value after another | A use by the constant that counts from it. `delete` refuses, naming the constants whose values would change; the last one of a group is free |
| Go: an embedded field through which the struct satisfies an interface; a struct tag; a function given to the linker; a name an assembly file of the package holds; a value given as `any`, to generic code or read as memory (`unsafe`) | Not complete, with the reason, when nothing uses it by name; beside the uses otherwise (`Beside these: …`) |
| TypeScript: a value passed as a type its class fits and does not name, `Partial` and `Pick` of one and types written in a function's body among them | Not complete, naming that type's member |
| TypeScript: `o[k]`, `for in`, `Object.keys`, `keyof T`, a spread or a rest, `JSON.stringify`, a value given as `any` or `unknown`, a decorator | Not complete, with the reason and one place, when nothing uses it by name |
| TypeScript: a framework or a tool, from where the file is: `GET` of a Next route, `load` in SvelteKit's `+page.ts`, a page's or a configuration's default export (Next, SvelteKit, Nuxt, React Router, Remix, Astro, `*.config.ts`) | Not complete, naming the framework. `delete` and `signature` refuse; `rename` refuses what goes by its name |

A TypeScript package of a workspace is often read by another through what its build wrote
(`"types": "dist/index.d.ts"`). Such a use counts as one of the source: jk follows the declaration
map, else the package's `tsconfig.json` (`rootDir`, `outDir`, `declarationDir`), else, in a bundled
file, the one module behind the package's entry that declares the name. Where none of these tells,
the answer is not complete and names the use, `rename` leaves it and says so, and `delete` refuses.
Build the package first: with no `dist` there is nothing to follow. A rename across packages is
checked after the packages between them are built again, so one that no script of a member builds
(only `tsc -b` at the root) is refused, with every file as it was.

`get(item, "price")`, where the parameter takes the keys of `item`'s type, is a use that a rename
edits; `"price" in item` is one matched by name.

Answers about anchors are never complete: anchors match by literal name.

## Anchors

An anchor is a name that code and files share but no compiler checks. The graph extracts
environment variables and configuration keys (`internal/graph/extract/envconfig`), and from the
outline tier's files container images (`image:`, by repository: every tag and digest of one is one
anchor), ports, services (compose services, Kubernetes Services, an Ingress's backends), CI jobs
(defined by a workflow, used by `needs`, `extends`, `dependencies`), Helm values (`config:`, used
by a template's `.Values.a.b`) and a Terraform variable's `TF_VAR_` name. Code reads an
environment variable by a literal name with `os.Getenv`, `os.LookupEnv` (Go) and `process.env.NAME`
(TypeScript, JavaScript), so `jk code usages env:SHOP_DB_URL` lists the manifest that sets it and
the code that reads it. The files a step, a script or a recipe runs by path are linked too. After a hand
edit renames or removes one, the next passing build lists the places that still use the old name
(at most five files, then `+N more`). A use a compiler bound is never listed; prose files are kept
in the record but not listed. A file's `usages` lead with its stale anchors. A CI run (`CI` set in
jk's environment) does no graph work after a build for a workspace nobody has asked a graph
question about; a question there indexes it, and later CI builds keep it fresh.

## Refactoring

A refactoring writes all its files or none (`internal/refactor/writer.go`). A file that changed
since the graph read it, a read-only one or a symbolic link refuses it, by name, with nothing
written. A file you save while the check build runs is never written over: when the build fails, the
others are restored, and the answer names yours and the directory that keeps the text of each before
the edits. If jk is killed on the way, the next refactoring in the workspace first puts the files
back and says so.

A project that does not build is refactored all the same where it can be: the build after the edits is compared
with one without them, by file and message, and the edits are kept when they add no error. The answer then says
"the project did not build before the edits either (1 error, the first …)". Where the package edited, or one that writes
the name, does not type-check, its uses cannot be known whole: nothing is edited, and the answer names the file to
fix. A Java member whose own sources do not compile has no exact facts, so nothing of it is refactored. Where
only tests do not compile, the change is kept, and the answer names each place in them that still writes the name ("Not
proven at …", "Left to check by hand: …").

Edits proven by a rebuild, or undone: `jk code rename`, `delete`, `move` (a static member),
`pull-up`. MCP `rename`, `delete`\*, `move`\*, `pull_up`\*. A file moves by `rename` of
`file:<path>` to its new path, a directory, or (Go, Java) a package's name (`example.com/shop/stock`,
`com.example.stock`: the file keeps its name in that package's directory), and a type to another package by `rename` to `pkg.T`, imports
fixed (Go and Java; TypeScript and JavaScript move files); `skill(topic="move")` answers so,
with the `call(tool="move", …)` for a static member. `rename` edits every use the compiler
bound and lists uses no compiler saw as `c1, c2, …` to apply with `--also` / `also=`. A rename or a
move changes no behaviour the compiler does not see, so the compile of every member it reaches is
its proof and no test runs; the answer says so and names the call that runs them. While uses
matched by name only remain, the edited members' tests run too (90 s at most), and the answer gives
their verdict. A use matched by name only may be of anything of that name, so it is left as written
and listed, unless the compiler itself refuses the change at that very place: then it is edited with
the rest, if that compiles, and named
(`Edited by name only (1): src/keys.ts:6 (inferred); the compiler pointed at each when …`). The
closing line is then "Left to check by hand: …", never "Nothing is left". A field's rename names the parameters and locals of its name it
left (`Left as they are: owner in Statement.line(Account,Ledger) (named like it, outside
Account).`). At a shorthand (`{ origin }`, `const { origin } = o`), one name for a property and its
value, a rename writes the two apart so the other keeps its name: the value's gives `{ origin:
source }`, the property's `{ start: origin }`; a use where a syntax error leaves that unknown is
never rewritten (a bound one refuses the rename, one matched by name is listed under `Left as they
are`). A file moved to another directory says what its edited lines now read when the list
does not show them, and what stayed (`calc/ still holds arith.go, calc_test.go.`).
In Go a type is renamed with the fields that embed it, and with what reaches a member by them
(`x.Base`); an embedded field is not renamed by itself. A Go module below the member's directory, in no
`go.work`, is not part of the check build: the type checker reads it again after the edit, a new error
there undoes it, and the answer says so ("the build does not cover gcsfs (a project of its own), …").
Where it cannot be read whole and names what changed, the answer says "Not proven in gcsfs: …".
A function that a `//go:linkname` line of another package names is renamed there as well; a
declaration an assembly file names is refused, as no build of a library checks that file.
A move of a file or a type edits the importers in such modules too, and is refused where one could no
longer import it (a move into `internal/`). Every refactoring of every kind goes through this check.
A module replaced by one that declares another path (`replace ex.com/lib => ../lib`, whose `go.mod` says
`ex.com/lib/v2`) is one set of symbols: a use under either path is in every answer, and either path
names it.
In a module whose path ends in a version (`example.com/lib/v2`, `gopkg.in/yaml.v3`) a declaration is named by its
package, as the code that uses it writes it (`lib.Foo`), by every command; `v2.Foo` and the whole path name it too.
A `delete` takes with a Go declaration the imports only it used.
A string under `[java]` of a `jk.toml` that names a Java, Kotlin, Groovy or Scala class (`[java.application] main`, an attribute, a processor in the
arguments of `javac`, a plugin's setting, `[java.test]`'s class names) is a use of it: a rename or a move edits it, in the class's own member, in the
workspace's root and in a member that has no class of that name itself, and a `delete` is refused. `main = "app.MainKt"` follows `Main.kt`
to its new name. `main` moved to another class takes the key with it, and is not renamed while a key starts a program with it. A
pattern (`app.Main*`) and a name in another table stay.
When a TypeScript type's values may be passed as the renamed one's, the closing line is "Left to check
by hand: …" in place of "Nothing is left".
A rename of a TypeScript or JavaScript export reaches what tests put in its module's place: the object that a factory of `vi.mock`, `vi.doMock`,
`jest.mock`, `jest.doMock` or `unstable_mockModule` returns (written in place, in a variable, by a function passed by
name, from `vi.hoisted`) and the export of that name in a `__mocks__` file. Where jk cannot follow a
factory (another file makes its object, or it is computed) the closing line is "Left to check by hand: what stands in for its module at …".
A TypeScript or JavaScript file that moves takes with it the entries of its `package.json` (`main`, `module`, `types`, `browser`, `exports`,
`bin`, `imports`, `files`, `typesVersions`) that name it, or that name what `tsc` writes from it by the
package's `tsconfig*.json` (`dist/index.js` of `src/index.ts`). An entry with a pattern (`./src/*.ts`), and one that
a bundler seems to build from the file, are listed under "Names the file or its own place, not edited"; a path to it in a `tsconfig.json`, a
bundler's or a test runner's configuration is listed as `c1, c2, …`. The answer then ends with "Not done: …".
What a file names by its own place is edited like an import, in the file moved and in those that name it:
`new URL("./job.ts", import.meta.url)`, also where it names `job.ts` as `./job.js`, `import.meta.resolve`, `require.resolve`, the module of a `vi.mock` or a `jest.mock`.
The package's files that no `tsconfig.json` includes (tests in `test/` beside `"include": ["src"]`, a script, a tool's configuration) are edited too. Listed
and not edited: an `import.meta.glob` or a `require.context` that takes other files than before, `__dirname`,
`import.meta.dirname` and `import.meta.url` in a file whose directory changed, and an alias in a component that no `tsconfig` has.
`--check` / `check=true` runs the tests whatever remains. Nothing is kept when the change does not compile;
failing tests keep the rename and show their verdict. A small edit set's answer shows each changed
line as it now reads (`path:line  text`), so there is nothing to read again; a wide one lists each
file's line numbers. Each MCP edit takes `base_sha` and ends with `new_sha` ([mcp.md](mcp.md)).

A template's expressions are uses matched by name (`internal/graph/extract/templates`): `${account.owner}`,
`*{owner}` under `th:object`, `th:field` (a property names its field and its `getX`/`isX`
accessors), Go's `{{.Total}}`, `{{range .Items}}`, `{{$o.Total}}` (fields or methods of Go
declarations), and `{{ account.owner }}`, in `.html`, `.jsp`, `.ftl`, `.tmpl`, `.gotmpl`, `.gohtml`,
`.mustache` and `.hbs` files. A rename lists them as candidates and runs the tests while they remain;
`also=c1` edits them. A comment or document writing the name as a use (`Ledger.post`,
`ledger.post`, `{@link Account#getOwner}`, `[Statement.Total]`; a function's call `Reserve(…)` or
`shop.Reserve`; a type's name as a word) is information, not work left. A mention is the name on
its own or qualified (`Type.name`, `Type#name`, `Type::name`, after its package's path), never one
segment of a longer dotted, dashed, slashed or underscored token (the key `inventory.reserve.max`,
`reserve-timeout`, `docs/Inventory/x`, `RESERVE_MAX`), which is neither counted nor listed, in
prose or in strings, unless it is a path to the file the rename moves (a Java type's
`src/main/java/shop/Inventory.java`), which `also=comments` rewrites to the new path. The answer gives those
mentions one line, `Left as written: 2 mentions in comments or docs (c3-c4: README.md:12,
docs/x.md:3); also="comments" renames them.` (their count, ids and first three places), and says the rename is done when nothing in code is left;
`also=comments` applies them. `-O jsonl`'s `code-rename` record lists every candidate whole
(`candidates`: id, path, line, col, where, grade and the line it read). A string literal writing it so (`"Ledger.post(%s)"`,
`t.Fatalf("Reserve(%d) = %v", …)`), in a Go, Java, TypeScript or JavaScript file, is listed
apart too, "In strings", never applied unasked, and applied with `also=strings`; the edited
members' tests then run after the build. A member's name alone in text is not listed (it is too
often a word), and where another declaration of the name is used, an unqualified spelling is listed
only in a declaration that uses the renamed one. A declaration's own doc comment that opens with
its name (`// Total is …`) is edited with it. With nothing left the answer says no string or comment
writes the name as a use ("Nothing is left in code" when prose is left), and names only what it
did not search. Not read: a message key (`#{…}`),
a page's script, a SQL column (its own anchor), a configuration file's keys. What still writes
the old name as a word, its first letter in either case, in any file the graph reads, the
answer lists after it ("Still spelled owner (7 places, …)"), each place with why it stayed:
another declaration (a local, by the function it is in), an anchor of that name (a column), or
text not proven a use of it; past 8 entries (a file's lines for one reason), the rest are
counted.

Per language: Java has rename, delete, move and pull up (`e2e/refactor_test.go`
`TestJavaRefactor`, `e2e/codecli_test.go` `TestJavaMove`, `TestJavaPullUp`). Go has rename
and delete (`TestGoRefactor`), and a file, a package or a top-level type moves by `rename` (above); the
verb `move`, for a static member, and `pull-up` are for Java alone, since Go has neither.

**Changing a function's parameters**: `jk code signature <address> <param>…`, MCP `signature`
(`address`, `params`, `check`). The params are the new list in order; each is one of:

- an old parameter's name, or its position from 1 (a destructured one has no name): kept as
  declared, every call passing what it passed;
- a declaration under an old parameter's name (`opts?: Options`): retyped or made optional, every
  call passing what it passed;
- a declaration, then ` <- `, then what every call passes for it (`scale: number <- 1`), where an
  old parameter's name stands for what that call passed for it, and a parameter that took the
  rest of the arguments for all of them separated by commas (`alias: string[] <- [alias]` turns
  `f(d, o, "a", "b")` into `f(d, ["a", "b"], …)`).

A declaration is the file's language's. One written in another language's form (`name: Type`,
`Type name`, `name Type`) is read as the language's own where it reads one way there, and the answer
says how it was read (`Read "ctx: context.Context" as "ctx context.Context"`); one that reads two
ways (`Count n` in TypeScript) is refused with both, and the call to make.

An old parameter no item names is removed, with its argument at every call; an argument that may do
something when evaluated (a call, an increment) and is now evaluated no more, or more than once, is
named in the answer. The function's
overrides and implementations (an interface method and the methods that implement or satisfy it)
change with it, and every call of any of them. In TypeScript and JavaScript that includes the objects written for its type,
whoever asks for it (a variable's type, a return, an argument, `satisfies`), and the classes inside a function; one that leaves
out the last parameters is given names for those now before its own (`_subject`). What only has the
shape of the type (a class without `implements`, an object no type asks for) is not edited but named with
its place under "Not done", as are `Parameters<typeof f>` and a call on a value that may be of that type.
A call on an `any` value is not searched for. A use that is no call it can rewrite is not edited
and is listed as not done: the function passed or assigned as a value, a call through `call`,
`apply` or `bind`, a list spread into its parameters, a call that leaves out a parameter its new
argument needs, a use matched by name only. The edits are proven as a rename's (the check build
passes, the type checker reads every file again, tests too, with no new problem, and it finds the
function used, in each file, as often as before) or every file is restored, and the answer lists the
not-done uses either way. So a test that passes the function as a value, and no longer compiles,
undoes the change. A change of parameters may change
behaviour, but no selection of the tests it reaches is sound yet: the tests run only with
`--check` / `check=true`, and the answer says they did not. Without `propagate`, a new parameter
whose calls all get the stated value is said with what `propagate` would do instead (`Passed
"auto" (stated) at 103 calls in 75 functions; propagate=true threads reason through them
instead.`); the calls in tests are counted apart, with their places, where some are and some are
not. A body that reads the new name, outside any declaration of its own that is in scope there,
is refused, naming what the use reads where jk knows (`… reads why at src/lib.ts:5, which names
the constant src/use.b at src/use.ts:4`), else saying jk cannot tell, with the remedy: take that
use out and put it back after the call. TypeScript and JavaScript
(`e2e/signature_test.go` `TestNodeTSSignature`), Go (`TestGoSignature`) and Java
(`e2e/javasignature_test.go` `TestJavaSignature`); not Kotlin, Groovy or Scala.
Constructors are refused, and documentation comments (`@param`) are not edited.

## What is missing

- **Extract interface** is a `jk code` verb and an MCP tool card, but jkd's engine does not serve
  it (`internal/refactor/engine.go`, `Available`): it answers that it is not available. No
  instance method moves through a field or parameter.
- **Kotlin, Groovy and Scala** have no syntactic extractor in `internal/graph/extract/syntactic`
  (Go, Java, TS, TSX, JS only): Kotlin's and Groovy's facts come from the classes their compile
  wrote, and an edited file is unread until the next build; Scala has none. A Groovy field another
  member's compile does not write is still graded `inferred` unless it is `final`: the other
  compiles' facts are not checked for writes of it.
- **Kotlin** compiles some uses away, and the answer says so. A call of an `inline` function is
  copied into its caller, a `const val`'s value into its reader, and a `@JvmName` function has another
  name in its classes: no answer about one says complete, a call that left a marker is listed by
  name, and `jk code delete` refuses one. An operator (`a[i]`, `a + b`) and a delegated property's
  `getValue` are listed on their line as `inferred`. Calls with default arguments, of extension
  functions, with value-class parameters and of accessors are exact. A Java constant that Kotlin
  reads is copied too: its readers are found by the name the source writes and listed as
  `inferred`, so an answer about a constant Kotlin may read is not complete. A lambda handed to an
  inline function that keeps it (`sortedBy { it.name }`, `compareBy { … }`) is compiled into a copy of
  that function's class; its uses are exact, in the function they are written in. Where the copy
  does not say which line it came from, they are listed at that function's name as `inferred`.
- **Groovy** code that reaches a property by index or through a method (`b[name]`, `b['code']`,
  `b.getProperty(name)`, `b.properties`), a method called by a name made at run time (`b."$name"()`),
  and a value of unknown type assigned to a typed variable, which Groovy coerces when it is a map
  (`Part p = q`), give no uses, and the answer does not know it.
- **An inherited member** used through a subclass, in Kotlin, Groovy or Java, is a use of the class
  or interface that declares it, the nearest one up the supertypes, as the JVM resolves it; a method
  the compiler wrote only to pass a call on (`by`, `@Delegate`, a trait's, an interface's default)
  is read as what it passes the call to.
- **Anchors**: routes come from OpenAPI documents and from the calls in code that register or
  request them, helper functions followed: a Go route helper in the file that calls it, a client's
  wrapper across files. A Go helper another file declares, and one held in an object or passed as a
  value, can be missed; tables and columns, and the queries that use them, come only from SQL files
  ([sql.md](sql.md)), ports only from manifests, compose files and container
  build files. JSON and bean properties are not extracted (`docs/plan.md`, Phase 4). A field's or type's anchors are not shown in its usages.
- Affected tests for Java from exact facts and test-read records are not done; `build/affected`
  answers from the graph's impact.
- Coverage is not by module: one Go file with type errors anywhere makes every Go answer not
  complete.
- **Go modules that are members of their own** (a `go.work`'s): an unexported type that no exported
  declaration of its package names is not related to an interface of a module that its own does not
  depend on. An answer about its method names such an interface and is not complete.
- A Go method called by name through reflection (`reflect.Value.MethodByName`, a template's
  `{{.Name}}`) is not listed as a use.
- What the order of a Java enum's constants gives (`ordinal()`) is not told.
- After a one-file body edit, the edited file is syntactic until the next build, and exact uses in
  other files can drop out of the answer (`e2e/BENCH.md`, "Graph creation": 43 of 881 sites).
- No ranked text search, no SCIP import or export, no LSP served outward (phase 2).
- jkd holds 143–530 MiB with a graph loaded, against a 200 MiB target.
