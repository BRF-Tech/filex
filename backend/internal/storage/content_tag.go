package storage

import "regexp"

// objectTag is an S3 ETag: a digest of the object's bytes, or of its parts'
// digests with the number of parts after it.
var objectTag = regexp.MustCompile(`^[0-9A-Fa-f]{32}(-[0-9]+)?$`)

// ContentTag names o's bytes when d is a store that keeps such a name: two
// objects of one size with one tag hold the same bytes, whatever their dates
// say. Two tags that differ say nothing (one object sent in parts, the other
// whole).
//
// "" everywhere else. ⚠ Not every driver's Etag is one: a web server makes its
// own of the size and the date, which is what the tag is asked to be better
// than.
func ContentTag(d Driver, o Object) string {
	if d == nil || !ObjectByObject(d) || !objectTag.MatchString(o.Etag) {
		return ""
	}
	return o.Etag
}
