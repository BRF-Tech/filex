package model

// The states of an AIDocument.
const (
	// AIDocumentReady: its vectors are stored and compared.
	AIDocumentReady = "ready"
	// AIDocumentFailed: the provider refused this text. It is not sent again
	// until the file or the profile changes.
	AIDocumentFailed = "failed"
)

// AIDocument is what the AI search index knows about one file (migration
// 00159): which text its vectors were made of, and by what.
type AIDocument struct {
	NodeID     int64
	Profile    string
	ContentSig string
	Chunks     int
	State      string
	UpdatedMs  int64
}

// AIVector is one passage of a file: where it stands in the extracted text
// (bytes) and its vector, one signed byte per dimension.
type AIVector struct {
	NodeID int64
	Chunk  int
	Start  int
	End    int
	Vec    []byte
}

// AIIndexStats is the AI search index in numbers.
type AIIndexStats struct {
	// Ready and Failed are the files of the profile asked about.
	Ready  int64
	Failed int64
	// Other are files indexed by another profile, waiting to be made again.
	Other int64
}
