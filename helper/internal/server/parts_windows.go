package server

import "golang.org/x/sys/windows"

// hideDir sets the hidden attribute on dir, so Explorer leaves the intermediates folder out of
// the user's download folder. A dot-prefixed name alone does not hide anything on Windows.
// Failure only leaves the folder visible, so errors are ignored.
func hideDir(dir string) {
	name, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return
	}
	attrs, err := windows.GetFileAttributes(name)
	if err != nil || attrs&windows.FILE_ATTRIBUTE_HIDDEN != 0 {
		return
	}
	_ = windows.SetFileAttributes(name, attrs|windows.FILE_ATTRIBUTE_HIDDEN)
}
