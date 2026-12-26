# Drops several files on one shortcut the way Explorer's "Send to" does: the
# shell's data object of the whole selection, given to the shortcut's own drop
# target. sendto.ps1 runs it in a process of its own, with a time limit.
#
#   pwsh -STA -File senddrop.ps1 -Link <shortcut> -List <text file, one path a line>
param(
  [Parameter(Mandatory)] [string]$Link,
  [Parameter(Mandatory)] [string]$List
)
$ErrorActionPreference = 'Stop'
Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
using ComTypes = System.Runtime.InteropServices.ComTypes;

public static class SendDrop {
  [StructLayout(LayoutKind.Sequential)] public struct Pt { public int X, Y; }

  [ComImport, Guid("00000122-0000-0000-C000-000000000046"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
  public interface IDropTarget {
    [PreserveSig] int DragEnter(ComTypes.IDataObject data, int keys, Pt at, ref int effect);
    [PreserveSig] int DragOver(int keys, Pt at, ref int effect);
    [PreserveSig] int DragLeave();
    [PreserveSig] int Drop(ComTypes.IDataObject data, int keys, Pt at, ref int effect);
  }
  [ComImport, Guid("43826d1e-e718-42ee-bc55-a1e261c37bfe"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
  public interface IShellItem {
    [return: MarshalAs(UnmanagedType.IUnknown)] object BindToHandler(IntPtr bind, ref Guid handler, ref Guid iid);
  }
  [ComImport, Guid("b63ea76d-1f85-456f-a19c-48159efa858b"), InterfaceType(ComInterfaceType.InterfaceIsIUnknown)]
  public interface IShellItemArray {
    [return: MarshalAs(UnmanagedType.IUnknown)] object BindToHandler(IntPtr bind, ref Guid handler, ref Guid iid);
  }
  [DllImport("shell32.dll", CharSet = CharSet.Unicode, PreserveSig = false)]
  static extern void SHParseDisplayName(string name, IntPtr bind, out IntPtr pidl, uint sfgaoIn, out uint sfgaoOut);
  [DllImport("shell32.dll", PreserveSig = false)]
  static extern void SHCreateShellItemArrayFromIDLists(uint count, IntPtr[] pidls, out IShellItemArray items);
  [DllImport("shell32.dll", CharSet = CharSet.Unicode, PreserveSig = false)]
  static extern void SHCreateItemFromParsingName(string name, IntPtr bind, ref Guid iid, out IShellItem item);
  [DllImport("ole32.dll")] static extern int OleInitialize(IntPtr reserved);

  public static string Run(string link, string[] files) {
    OleInitialize(IntPtr.Zero);
    var pidls = new IntPtr[files.Length];
    uint ignored;
    for (int i = 0; i < files.Length; i++) SHParseDisplayName(files[i], IntPtr.Zero, out pidls[i], 0, out ignored);
    IShellItemArray items;
    SHCreateShellItemArrayFromIDLists((uint)pidls.Length, pidls, out items);
    var dataHandler = new Guid("b8c0bd9f-ed24-455c-83e6-d5390c4fe8c4");   // BHID_DataObject
    var dataIid = new Guid("0000010e-0000-0000-C000-000000000046");
    var data = (ComTypes.IDataObject)items.BindToHandler(IntPtr.Zero, ref dataHandler, ref dataIid);
    var itemIid = typeof(IShellItem).GUID;
    IShellItem target;
    SHCreateItemFromParsingName(link, IntPtr.Zero, ref itemIid, out target);
    var uiHandler = new Guid("3981e225-f559-11d3-8e3a-00c04f6837d5");     // BHID_SFUIObject
    var dropIid = typeof(IDropTarget).GUID;
    var drop = (IDropTarget)target.BindToHandler(IntPtr.Zero, ref uiHandler, ref dropIid);
    int effect = 1 | 2 | 4;
    int enter = drop.DragEnter(data, 1, new Pt(), ref effect);
    int offered = effect;
    effect = 1 | 2 | 4;
    int dropped = drop.Drop(data, 1, new Pt(), ref effect);
    return "enter 0x" + enter.ToString("x") + " effect " + offered + ", drop 0x" + dropped.ToString("x");
  }
}
'@
$files = [string[]](Get-Content -LiteralPath $List -Encoding utf8 | Where-Object { $_ })
[SendDrop]::Run($Link, $files)
# The shell may start the program from this process after Drop returned.
Start-Sleep -Seconds 8
