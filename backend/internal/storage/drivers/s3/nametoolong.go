package s3

import (
	"errors"
	"fmt"

	"github.com/aws/smithy-go"

	"github.com/brf-tech/filex/backend/internal/storage"
)

// nameRefusal answers err as storage.ErrNameTooLong, the store's own error kept
// beside it, when the store refused the object for the length of its key; nil
// otherwise. A key holds 1024 bytes, folders included, and a store that is asked
// for more answers KeyTooLongError. Decided where sizeRefusal is, for the same
// reason: every operation passes there.
//
// Only the store's own word counts. A gateway that answers a long key with a
// plain 500 cannot be told from one that is broken.
func nameRefusal(err error) error {
	var api smithy.APIError
	if !errors.As(err, &api) || api.ErrorCode() != "KeyTooLongError" {
		return nil
	}
	return fmt.Errorf("%w: %w", storage.ErrNameTooLong, err)
}
