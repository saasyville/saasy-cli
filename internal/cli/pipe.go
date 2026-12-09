package cli

import (
	"os"
	"os/signal"
	"syscall"
)

// brokenPipe takes the broken-pipe signal of a program that goes on without
// its readers (KeepOnBrokenPipe). Nothing reads it: a signal that finds it
// full is dropped, which is all that is wanted of it.
var brokenPipe = make(chan os.Signal, 1)

// KeepOnBrokenPipe has the program go on when what reads its standard output
// and standard error has gone: a write there then fails with EPIPE, and the
// writer drops it. Without it, Go ends a program with SIGPIPE at its first
// write to a broken pipe on descriptor 1 or 2 (os/signal;
// .saasy/blueprints/knowledge/gotchas.md).
//
// The signal is taken, not ignored: an ignored signal stays ignored in every
// program started after it, across exec, and git, the code host's CLI, the
// sandbox runtime, and a gate's commands are started with SIGPIPE as they
// always were. A signal taken is set back to its default in a child.
func KeepOnBrokenPipe() { signal.Notify(brokenPipe, syscall.SIGPIPE) }
