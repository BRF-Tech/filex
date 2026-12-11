//go:build amd64 || arm64

package cloudfiles

import (
	"testing"
	"unsafe"
)

// The sizes and offsets of cfapi.h's structs on 64-bit Windows (from the
// Windows SDK headers, checked against windows-sys' bindings). A Go field
// that drifts here hands the platform garbage without any error.
func TestStructLayouts(t *testing.T) {
	var ci cfCallbackInfo
	var ph cfPlaceholderCreateInfo
	var reg cfSyncRegistration
	var std cfPlaceholderStandardInfo
	checks := []struct {
		name string
		got  uintptr
		want uintptr
	}{
		{"sizeof CF_CALLBACK_INFO", unsafe.Sizeof(ci), 152},
		{"CF_CALLBACK_INFO.ConnectionKey", unsafe.Offsetof(ci.ConnectionKey), 8},
		{"CF_CALLBACK_INFO.VolumeSerialNumber", unsafe.Offsetof(ci.VolumeSerialNumber), 40},
		{"CF_CALLBACK_INFO.SyncRootFileId", unsafe.Offsetof(ci.SyncRootFileId), 48},
		{"CF_CALLBACK_INFO.FileId", unsafe.Offsetof(ci.FileId), 72},
		{"CF_CALLBACK_INFO.FileSize", unsafe.Offsetof(ci.FileSize), 80},
		{"CF_CALLBACK_INFO.FileIdentity", unsafe.Offsetof(ci.FileIdentity), 88},
		{"CF_CALLBACK_INFO.NormalizedPath", unsafe.Offsetof(ci.NormalizedPath), 104},
		{"CF_CALLBACK_INFO.TransferKey", unsafe.Offsetof(ci.TransferKey), 112},
		{"CF_CALLBACK_INFO.PriorityHint", unsafe.Offsetof(ci.PriorityHint), 120},
		{"CF_CALLBACK_INFO.ProcessInfo", unsafe.Offsetof(ci.ProcessInfo), 136},
		{"CF_CALLBACK_INFO.RequestKey", unsafe.Offsetof(ci.RequestKey), 144},
		{"sizeof CF_OPERATION_INFO", unsafe.Sizeof(cfOperationInfo{}), 48},
		{"CF_SIZE_OF_OP_PARAM(TransferData)", unsafe.Sizeof(cfOpTransferData{}), 40},
		{"CF_SIZE_OF_OP_PARAM(TransferPlaceholders)", unsafe.Sizeof(cfOpTransferPlaceholders{}), 40},
		{"CF_SIZE_OF_OP_PARAM(AckDelete)", unsafe.Sizeof(cfOpAck{}), 16},
		{"CF_SIZE_OF_OP_PARAM(AckDehydrate)", unsafe.Sizeof(cfOpAckDehydrate{}), 32},
		{"sizeof FILE_BASIC_INFO", unsafe.Sizeof(fileBasicInfo{}), 40},
		{"sizeof CF_FS_METADATA", unsafe.Sizeof(cfFsMetadata{}), 48},
		{"sizeof CF_PLACEHOLDER_CREATE_INFO", unsafe.Sizeof(ph), 88},
		{"CF_PLACEHOLDER_CREATE_INFO.FileIdentity", unsafe.Offsetof(ph.FileIdentity), 56},
		{"CF_PLACEHOLDER_CREATE_INFO.Flags", unsafe.Offsetof(ph.Flags), 68},
		{"CF_PLACEHOLDER_CREATE_INFO.Result", unsafe.Offsetof(ph.Result), 72},
		{"CF_PLACEHOLDER_CREATE_INFO.CreateUsn", unsafe.Offsetof(ph.CreateUsn), 80},
		{"sizeof CF_CALLBACK_REGISTRATION", unsafe.Sizeof(cfCallbackRegistration{}), 16},
		{"sizeof CF_SYNC_REGISTRATION", unsafe.Sizeof(reg), 72},
		{"CF_SYNC_REGISTRATION.ProviderId", unsafe.Offsetof(reg.ProviderId), 52},
		{"sizeof CF_SYNC_POLICIES", unsafe.Sizeof(cfSyncPolicies{}), 24},
		{"CF_PLACEHOLDER_STANDARD_INFO.FileIdentityLength", unsafe.Offsetof(std.FileIdentityLength), 56},
		{"CF_PLACEHOLDER_STANDARD_INFO.FileIdentity", cfPlaceholderStandardIdentityOffset, 60},
		{"sizeof CF_PROCESS_INFO", unsafe.Sizeof(cfProcessInfo{}), 48},
		{"fetch-data params RequiredFileOffset", unsafe.Offsetof(cfFetchDataParams{}.RequiredFileOffset), 8},
		{"fetch-data params LastDehydrationReason", unsafe.Offsetof(cfFetchDataParams{}.LastDehydrationReason), 48},
		{"rename params path", unsafe.Offsetof(cfRenameParams{}.Path), 8},
		{"cancel params FileOffset", unsafe.Offsetof(cfCancelParams{}.FileOffset), 8},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s = %d, want %d", c.name, c.got, c.want)
		}
	}
}
