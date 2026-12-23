package staging

import "io"

// SetPartOut puts w's answer in front of every part's file.
func (a *Area) SetPartOut(w func(io.Writer) io.Writer) { a.partOut = w }
