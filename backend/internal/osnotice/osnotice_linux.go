package osnotice

func command(title, text string) (args, env []string) {
	return []string{"notify-send", "--app-name=filex", "--", title, plain.Replace(text)}, nil
}
