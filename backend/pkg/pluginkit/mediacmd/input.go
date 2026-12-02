package mediacmd

// # The input side: what ffmpeg may read a user's file as
//
// ffmpeg picks the demuxer of an input by looking at its bytes, not at its
// name. Most demuxers read a container that holds its own media, but some
// read a LIST of other places to open: a DASH manifest, an ffconcat script,
// an HLS playlist, an SDP description. A user's file that is one of those,
// named film.mp4, makes ffmpeg open what the list names (task #390, measured
// on ffmpeg 8.1.3, the 0.62.1 image's):
//
//   - DASH: any file on the server with a media extension (mp4, mov, webm,
//     m4a, ts, ...), by absolute path, read as the picture of a thumbnail.
//   - ffconcat: files next to the input (concat's safe mode refuses absolute
//     paths and addresses, not relative names).
//   - HLS is not picked from content by 8.1.3 (it wants an m3u8 name or
//     type); an older ffmpeg picks it too.
//   - Addresses: a local input's nested opens are held to file,crypto,data by
//     ffmpeg itself; an input read over http (the stream's loopback source)
//     would not be.
//
// So every ffmpeg and ffprobe filex runs on a user's file gets InputGuard
// before its -i: the format whitelist (FormatWhitelist, containers only; no
// list, playlist, manifest, image-sequence or device reader) and the one
// protocol the input is read over. Concat's `-safe 1` is not passed: concat
// is not on the whitelist at all, safe mode is its default, and a demuxer
// option the chosen demuxer does not take is an error in ffmpeg.
//
// Callers: the thumbnail pipeline (internal/thumb, video frames and audio
// waveforms, LocalProtocols), media_probe and the stream's transcode
// (internal/wasmplugin, ProtocolWhitelist). engine_run's ffmpeg is held by
// its own rule (CheckCommand): a conversion reads more than these containers
// (pictures, subtitles, raw streams, lavfi), and its list
// (CommandFormatWhitelist, command.go) is this one with those added - one
// list of containers for both.

// LocalProtocols is the protocol a file filex hands ffmpeg on disk is read
// over: a path, or the descriptor a thumbnail program inherits (/dev/fd/3).
const LocalProtocols = "file"

// InputGuard is what goes before the -i of every user's file filex gives
// ffmpeg or ffprobe: the protocols it may be read over and the demuxers it
// may be read with (FormatWhitelist). protocols is LocalProtocols for a file
// on disk, ProtocolWhitelist for the stream's loopback source.
func InputGuard(protocols string) []string {
	return []string{"-protocol_whitelist", protocols, "-format_whitelist", FormatWhitelist}
}
