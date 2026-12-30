// Package coeditclient takes part in editing a text together, from the command
// line (#630): it joins the session of a file, reads what the others write,
// adds its own changes and saves. The browser's half is packages/core
// lib/coeditSession and lib/e2eoffice; the relay between them is
// internal/coedit, whose routes for texts are /api/files/coedit
// (docs/BACKEND.md).
//
// The server puts the members' entries in one order and can read none of an
// encrypted folder's: the session's key is made by the member that started it
// and sealed with the folder key. The place, the writer and the counter of an
// entry are bound into its seal, and each names the one before it, so a server
// that leaves one out, moves, repeats or alters one is found out here
// (LogError).
//
// A change is an internal/textot operation. The session's text is its base
// document (the file's bytes when the session began, read as UTF-8 and nothing
// done to them: the byte order mark and the line ends are part of the text)
// with every `text` entry of the log made in it, in order.
//
//	s, err := coeditclient.Join(ctx, coeditclient.Options{Client: c, Path: "docs://X/notes.md"})
//	defer s.Leave(ctx)
//	for {
//		select {
//		case <-s.Ready():
//			for _, e := range s.Entries() { … }  // s.Text() now has them
//		case <-edited:
//			err = s.AppendText(op)               // made against s.Text()
//		case <-s.Done():
//			return s.Err()
//		}
//	}
//
// ⚠ Runs on a person's machine and never in the server: it opens what the
// server must not be able to (internal/e2edecrypt imports_test.go).
package coeditclient
