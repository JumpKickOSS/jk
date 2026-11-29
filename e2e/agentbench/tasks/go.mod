// The agent bench's hidden task files: a module of their own, so the tree's ./... leaves them out (they
// are copied into a task's sandbox, where they compile against its fixture).
module jumpkick.build/agentbench-tasks

go 1.26
