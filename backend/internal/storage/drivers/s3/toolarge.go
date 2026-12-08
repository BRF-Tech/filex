package s3

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/aws/smithy-go"

	"github.com/brf-tech/filex/backend/internal/storage"
)

// A store that refuses an object for its size answers EntityTooLarge (AWS,
// MinIO, Ceph RGW, Hetzner, B2, R2): a single PUT past the protocol's 5 GiB
// ceiling, a part past it, or an object past the store's own limit. Some
// gateways in front of a store answer a bare 413 with no S3 body.
//
// Issue #159: filex passed that error on as it was, every door read it as a
// fault of its own, and the S3 gateway answered `500 InternalError`. A client
// takes a 500 for something that may pass and asks again: ClickHouse retried
// a completion that could never succeed, re-sending the whole multi-gigabyte
// object each time. storage.ErrTooLarge is the one answer every door knows
// (storage.IsTooLarge) - S3 400 EntityTooLarge, the explorer 413, FTP 552.
//
// It is decided once, for every operation the driver makes, in the operation
// middleware (resilience.go): PutObject, UploadPart and
// CompleteMultipartUpload all reach the store's limit, and a new caller of the
// SDK cannot forget it.

// sizeRefusal answers err as storage.ErrTooLarge, the store's own error kept
// beside it, when the store refused the object for its size; nil otherwise.
func sizeRefusal(err error) error {
	if !refusedForSize(err) {
		return nil
	}
	return fmt.Errorf("%w: %w", storage.ErrTooLarge, err)
}

// refusedForSize reports the store's EntityTooLarge, or a 413 from whatever
// answered in its place.
func refusedForSize(err error) bool {
	if err == nil {
		return false
	}
	var api smithy.APIError
	if errors.As(err, &api) && api.ErrorCode() == "EntityTooLarge" {
		return true
	}
	var status interface{ HTTPStatusCode() int }
	return errors.As(err, &status) && status.HTTPStatusCode() == http.StatusRequestEntityTooLarge
}
