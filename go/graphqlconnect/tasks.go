package graphqlconnect

import "sync"

// task is one unit of work run by runTasks. concurrent marks work that calls an
// RPC, directly or in a descendant, so it may run alongside other concurrent
// tasks.
type task struct {
	concurrent bool
	run        func()
}

// runTasks runs every task once and returns when they all finish. Tasks that do
// not call RPC run on the calling goroutine. Concurrent tasks run in parallel,
// with the last one on the calling goroutine, so a single unit of work starts no
// goroutine and a multi-task fan-out only starts one per extra task.
//
// Non-concurrent tasks run after concurrent tasks because some of them wait on
// channels filled by concurrent root lookup tasks; running them first could
// deadlock when the producer stays on the calling goroutine.
func runTasks(tasks []task) {
	var concurrent []func()
	for _, t := range tasks {
		if t.concurrent {
			concurrent = append(concurrent, t.run)
		}
	}
	switch n := len(concurrent); n {
	case 0:
	case 1:
		concurrent[0]()
	default:
		var wg sync.WaitGroup
		wg.Add(n - 1)
		for _, run := range concurrent[:n-1] {
			go func() {
				defer wg.Done()
				run()
			}()
		}
		concurrent[n-1]()
		wg.Wait()
	}
	for _, t := range tasks {
		if !t.concurrent {
			t.run()
		}
	}
}
