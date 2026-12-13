// The TypeScript agent bench's injected, hidden and solution files: a module of their own, so the
// tree's ./... leaves them out (they are copied into a task's sandbox, where they compile against
// its project).
module jumpkick.build/agentbench-ts-tasks

go 1.26
