package thumb

// MakeClip exposes the ffmpeg fixture builder to the external test package, so
// a test there makes its clip in a temporary directory instead of reading one
// from outside the Go module (the release tool mirrors backend/ alone).
var MakeClip = makeClip

// IsHEIFContainer exposes the HEIF content check generateHEIF makes before
// ImageMagick is started (task #387).
var IsHEIFContainer = isHEIFContainer

// AcquireVideoSlot exposes the video thumbnails' slots (task #385), so a test
// can hold them.
var AcquireVideoSlot = acquireVideoSlot
