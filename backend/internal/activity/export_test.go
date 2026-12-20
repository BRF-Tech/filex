package activity

// QueueSize is the writer's queue, for the test that fills it.
const QueueSize = queueSize

// Install makes r the recorder Record writes to WITHOUT starting it, so a
// test can fill its queue; the returned func puts back the one before.
func Install(r *Recorder) (restore func()) {
	prev := current.Load()
	current.Store(r)
	return func() { current.Store(prev) }
}
