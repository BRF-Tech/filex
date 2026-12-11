// Package cloudfiles is the Windows Cloud Files layer of "Files On-Demand":
// a folder whose files show in Explorer with their real names, sizes and
// dates but whose bytes stay on the server until something opens them
// (the way OneDrive works). Design: docs/handovers/2026-12-09-files-on-demand-design.md.
//
// # What lives here and what does not
//
// Only the platform: registering the folder as a sync root with Explorer
// (WinRT StorageProviderSyncRootManager, through generated winrt-go +
// go-ole bindings), connecting to it (cldapi.dll), turning the platform's
// callbacks into calls on a Provider, and the handful of placeholder
// operations (create, update, mark in sync, hydrate, dehydrate, read state).
// It knows nothing about filex servers, accounts or the sync rules: the
// engine implements Provider and decides. That split is what lets the engine
// be tested against a fake on any OS, and lets this package be copied on its
// own into the public lab repository that tests it on GitHub's Windows
// runners (it imports nothing from filex).
//
// # No cgo
//
// filex is CGO_ENABLED=0 on every platform. cldapi.dll is loaded at run time
// with x/sys/windows, and the callbacks are syscall.NewCallback functions,
// which the Go runtime runs safely on the platform's own thread-pool threads
// without cgo (runtime: an extra M is taken for a foreign thread when
// GOOS == "windows" as well as with cgo). The implementation is windows on
// amd64 and arm64 only, the two Windows targets filex ships; the struct
// layouts below are the 64-bit ones. Everywhere else the package compiles to
// stubs that report ErrUnsupported.
package cloudfiles
