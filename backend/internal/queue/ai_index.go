package queue

// The AI search's jobs (internal/aisearch), in a pool of their own that runs
// only while the feature is on. Declared here, with every other job type.
const (
	// TypeAIIndex indexes one file whose text has just changed.
	TypeAIIndex = "ai_index"
	// TypeAIBackfill walks every file and indexes what is missing, stale or
	// made by another model; it re-queues itself page by page, and once a day.
	TypeAIBackfill = "ai_backfill"
)

// PayloadInt64 reads a whole number from a payload, whichever way the driver
// kept it (a JSON number comes back as float64). 0 when there is none.
func PayloadInt64(p map[string]any, key string) int64 { return payloadInt64(p, key) }
