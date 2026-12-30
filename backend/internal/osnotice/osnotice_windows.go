package osnotice

// toast shows it under PowerShell's own name: a program that is not installed
// has none. The texts are in the environment, never part of the script.
const toast = `$ErrorActionPreference='Stop'
[void][Windows.UI.Notifications.ToastNotificationManager,Windows.UI.Notifications,ContentType=WindowsRuntime]
$x=[Windows.UI.Notifications.ToastNotificationManager]::GetTemplateContent([Windows.UI.Notifications.ToastTemplateType]::ToastText02)
$t=$x.GetElementsByTagName('text')
[void]$t.Item(0).AppendChild($x.CreateTextNode($env:FILEX_NOTICE_TITLE))
[void]$t.Item(1).AppendChild($x.CreateTextNode($env:FILEX_NOTICE_TEXT))
$id='{1AC14E77-02E7-4E5D-B744-2EB1AE5198B7}\WindowsPowerShell\v1.0\powershell.exe'
[Windows.UI.Notifications.ToastNotificationManager]::CreateToastNotifier($id).Show([Windows.UI.Notifications.ToastNotification]::new($x))`

func command(title, text string) (args, env []string) {
	return []string{"powershell.exe", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", toast},
		[]string{"FILEX_NOTICE_TITLE=" + title, "FILEX_NOTICE_TEXT=" + text}
}
