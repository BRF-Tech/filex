package osnotice

// The texts are arguments, never part of the script.
func command(title, text string) (args, env []string) {
	return []string{"osascript",
		"-e", "on run argv",
		"-e", "display notification (item 2 of argv) with title (item 1 of argv)",
		"-e", "end run",
		title, text}, nil
}
