## JumpKick

`jk` builds and tests this project. On a project of a few files, read and edit as usual, and run the tests once, in the same step as your last edit (`jk test`).
Use `jk code rename` to rename or move a symbol or `file:path`, and `jk code usages` for who uses a symbol, where grep would be slow or unsure.
When `jk code rename` succeeds the task is done: it compiled every use, so no re-read, grep or build is needed unless the task asks for tests.
