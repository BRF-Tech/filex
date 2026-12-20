# Windows' own save window (the common item dialog every program uses), with
# the name already in it and Save pressed, then the file written as the
# program that opened it would. Run in a process of its own, -STA.
param([Parameter(Mandatory)][string]$Path)
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Windows.Forms
Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
using System.Threading;
public static class Dlg {
  [DllImport("user32", CharSet = CharSet.Unicode)] static extern IntPtr FindWindowW(string c, string t);
  [DllImport("user32")] static extern bool PostMessageW(IntPtr h, uint m, IntPtr w, IntPtr l);
  // Presses Save; a window still there 20 s later (it shows an error) is closed.
  public static void Press(string title) {
    var t = new Thread(() => {
      IntPtr h = IntPtr.Zero;
      for (int i = 0; i < 100 && h == IntPtr.Zero; i++) { Thread.Sleep(200); h = FindWindowW("#32770", title); }
      if (h == IntPtr.Zero) return;
      Thread.Sleep(2000);
      PostMessageW(h, 0x0111, new IntPtr(1), IntPtr.Zero);
      Thread.Sleep(20000);
      for (int i = 0; i < 5; i++) {
        h = FindWindowW("#32770", title);
        if (h == IntPtr.Zero) return;
        PostMessageW(h, 0x0111, new IntPtr(2), IntPtr.Zero);
        Thread.Sleep(1000);
      }
      Environment.Exit(3);
    });
    t.IsBackground = true; t.Start();
  }
}
'@
$d = [System.Windows.Forms.SaveFileDialog]::new()
$d.Title = 'filex lab save'
$d.Filter = 'Text|*.txt'
$d.InitialDirectory = Split-Path $Path
$d.FileName = Split-Path -Leaf $Path
[Dlg]::Press($d.Title)
$r = $d.ShowDialog()
if ($r -ne 'OK') { "the window ended with $r"; exit 4 }
"chosen $($d.FileName) (tries the name: $($d.CheckWriteAccess))"
[System.IO.File]::WriteAllText($d.FileName, 'written by the program')
