//go:build amd64 || arm64

package cloudfiles

import "unsafe"

// cfapi.h's constants and structs, by hand, in their 64-bit layouts. They
// carry no Windows dependency so layout_test.go can pin every size and
// offset on any 64-bit build machine: Go lays a struct out the same way on
// every OS of one architecture, and on amd64 and arm64 that is MSVC's
// natural alignment. Names follow cfapi.h so a reader can look each one up.

// guid is GUID.
type guid struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

// CF_CALLBACK_TYPE
const (
	cfCallbackTypeFetchData                 = 0
	cfCallbackTypeValidateData              = 1
	cfCallbackTypeCancelFetchData           = 2
	cfCallbackTypeFetchPlaceholders         = 3
	cfCallbackTypeCancelFetchPlaceholders   = 4
	cfCallbackTypeNotifyFileOpenCompletion  = 5
	cfCallbackTypeNotifyFileCloseCompletion = 6
	cfCallbackTypeNotifyDehydrate           = 7
	cfCallbackTypeNotifyDehydrateCompletion = 8
	cfCallbackTypeNotifyDelete              = 9
	cfCallbackTypeNotifyDeleteCompletion    = 10
	cfCallbackTypeNotifyRename              = 11
	cfCallbackTypeNotifyRenameCompletion    = 12
	cfCallbackTypeNone                      = -1
)

// CF_CONNECT_FLAGS
const (
	cfConnectFlagRequireProcessInfo         = 0x2
	cfConnectFlagRequireFullFilePath        = 0x4
	cfConnectFlagBlockSelfImplicitHydration = 0x8
)

// CF_OPERATION_TYPE
const (
	cfOperationTypeTransferData         = 0
	cfOperationTypeAckData              = 2
	cfOperationTypeTransferPlaceholders = 4
	cfOperationTypeAckDehydrate         = 5
	cfOperationTypeAckDelete            = 6
	cfOperationTypeAckRename            = 7
)

// Flags of the callbacks and operations used here.
const (
	cfCallbackDeleteFlagIsDirectory = 0x1
	cfCallbackDeleteFlagIsUndelete  = 0x2

	cfCallbackRenameFlagIsDirectory   = 0x1
	cfCallbackRenameFlagSourceInScope = 0x2
	cfCallbackRenameFlagTargetInScope = 0x4

	cfCallbackFetchDataFlagExplicitHydration = 0x2

	cfOperationTransferPlaceholdersFlagDisableOnDemandPopulation = 0x2

	cfPlaceholderCreateFlagDisableOnDemandPopulation = 0x1
	cfPlaceholderCreateFlagMarkInSync                = 0x2
	cfPlaceholderCreateFlagSupersede                 = 0x4

	cfCreateFlagNone = 0

	cfUpdateFlagVerifyInSync              = 0x1
	cfUpdateFlagMarkInSync                = 0x2
	cfUpdateFlagDehydrate                 = 0x4
	cfUpdateFlagEnableOnDemandPopulation  = 0x8
	cfUpdateFlagDisableOnDemandPopulation = 0x10
	cfUpdateFlagClearInSync               = 0x40

	cfConvertFlagMarkInSync               = 0x1
	cfConvertFlagDehydrate                = 0x2
	cfConvertFlagEnableOnDemandPopulation = 0x4

	cfInSyncStateNotInSync = 0
	cfInSyncStateInSync    = 1

	cfPinStateUnspecified = 0
	cfPinStatePinned      = 1
	cfPinStateUnpinned    = 2
	cfPinStateExcluded    = 3
	cfPinStateInherit     = 4

	cfSetPinFlagNone    = 0
	cfSetPinFlagRecurse = 0x1

	cfPlaceholderInfoStandard = 1

	cfPlaceholderStatePlaceholder     = 0x1
	cfPlaceholderStateSyncRoot        = 0x2
	cfPlaceholderStateInSync          = 0x8
	cfPlaceholderStatePartial         = 0x10
	cfPlaceholderStatePartiallyOnDisk = 0x20
	cfPlaceholderStateInvalid         = 0xFFFFFFFF

	// CF_EOF: "to the end of the file" for a length.
	cfEOF = -1
)

// CF_HYDRATION_POLICY / CF_POPULATION_POLICY / CF_INSYNC_POLICY values, for
// the CfRegisterSyncRoot path the spike compares with WinRT's.
const (
	cfHydrationPolicyFull                         = 2
	cfHydrationModifierAutoDehydrationAllowed     = 0x4
	cfPopulationPolicyFull                        = 2
	cfInSyncPolicyPreserveForEngine               = 0x80000000
	cfRegisterFlagUpdate                          = 0x1
	cfRegisterFlagDisableOnDemandPopulationOnRoot = 0x2
	cfRegisterFlagMarkInSyncOnRoot                = 0x4
)

// NTSTATUS values a provider hands back in CompletionStatus.
const (
	statusSuccess                 = 0
	statusUnsuccessful            = 0xC0000001
	statusAccessDenied            = 0xC0000022
	statusCloudFileUnsuccessful   = 0xC000CF0B
	statusCloudFileRequestAborted = 0xC000CF14
	statusCloudFileAccessDenied   = 0xC000CF18
)

// Win32 file attributes this package reads or sets.
const (
	fileAttributeReadonly           = 0x1
	fileAttributeDirectory          = 0x10
	fileAttributeNormal             = 0x80
	fileAttributeOffline            = 0x1000
	fileAttributePinned             = 0x80000
	fileAttributeUnpinned           = 0x100000
	fileAttributeRecallOnOpen       = 0x40000
	fileAttributeRecallOnDataAccess = 0x400000
)

// CF_CALLBACK_INFO
type cfCallbackInfo struct {
	StructSize             uint32
	ConnectionKey          int64
	CallbackContext        uintptr
	VolumeGuidName         *uint16
	VolumeDosName          *uint16
	VolumeSerialNumber     uint32
	SyncRootFileId         int64
	SyncRootIdentity       unsafe.Pointer
	SyncRootIdentityLength uint32
	FileId                 int64
	FileSize               int64
	FileIdentity           unsafe.Pointer
	FileIdentityLength     uint32
	NormalizedPath         *uint16
	TransferKey            int64
	PriorityHint           uint8
	CorrelationVector      unsafe.Pointer
	ProcessInfo            *cfProcessInfo
	RequestKey             int64
}

// CF_PROCESS_INFO
type cfProcessInfo struct {
	StructSize    uint32
	ProcessId     uint32
	ImagePath     *uint16
	PackageName   *uint16
	ApplicationId *uint16
	CommandLine   *uint16
	SessionId     uint32
}

// The members of CF_CALLBACK_PARAMETERS' union that this package reads. The
// union starts at offset 8 (after ParamSize and padding to its 8-byte
// alignment); paramsUnion returns it.
type cfCancelParams struct {
	Flags      int32
	FileOffset int64
	Length     int64
}

type cfFetchDataParams struct {
	Flags                 int32
	RequiredFileOffset    int64
	RequiredLength        int64
	OptionalFileOffset    int64
	OptionalLength        int64
	LastDehydrationTime   int64
	LastDehydrationReason int32
}

type cfFetchPlaceholdersParams struct {
	Flags   int32
	Pattern *uint16
}

type cfFlagsParams struct {
	Flags int32
}

type cfDehydrateParams struct {
	Flags  int32
	Reason int32
}

// Rename (TargetPath) and rename completion (SourcePath) share the shape.
type cfRenameParams struct {
	Flags int32
	Path  *uint16
}

func paramsUnion(p unsafe.Pointer) unsafe.Pointer { return unsafe.Add(p, 8) }

// CF_OPERATION_INFO
type cfOperationInfo struct {
	StructSize        uint32
	Type              int32
	ConnectionKey     int64
	TransferKey       int64
	CorrelationVector unsafe.Pointer
	SyncStatus        unsafe.Pointer
	RequestKey        int64
}

// CF_OPERATION_PARAMETERS, one struct per operation used: ParamSize, padding
// to the union's alignment, then the member. ParamSize is the size of the
// whole struct, which is CF_SIZE_OF_OP_PARAM(member) in cfapi.h.
type cfOpTransferData struct {
	ParamSize        uint32
	_                uint32
	Flags            int32
	CompletionStatus uint32
	Buffer           unsafe.Pointer
	Offset           int64
	Length           int64
}

type cfOpTransferPlaceholders struct {
	ParamSize             uint32
	_                     uint32
	Flags                 int32
	CompletionStatus      uint32
	PlaceholderTotalCount int64
	PlaceholderArray      unsafe.Pointer
	PlaceholderCount      uint32
	EntriesProcessed      uint32
}

type cfOpAck struct { // ACK_DELETE and ACK_RENAME
	ParamSize        uint32
	_                uint32
	Flags            int32
	CompletionStatus uint32
}

type cfOpAckDehydrate struct {
	ParamSize          uint32
	_                  uint32
	Flags              int32
	CompletionStatus   uint32
	FileIdentity       unsafe.Pointer
	FileIdentityLength uint32
}

// FILE_BASIC_INFO
type fileBasicInfo struct {
	CreationTime   int64
	LastAccessTime int64
	LastWriteTime  int64
	ChangeTime     int64
	FileAttributes uint32
}

// CF_FS_METADATA
type cfFsMetadata struct {
	BasicInfo fileBasicInfo
	FileSize  int64
}

// CF_PLACEHOLDER_CREATE_INFO
type cfPlaceholderCreateInfo struct {
	RelativeFileName   *uint16
	FsMetadata         cfFsMetadata
	FileIdentity       unsafe.Pointer
	FileIdentityLength uint32
	Flags              int32
	Result             int32
	CreateUsn          int64
}

// CF_CALLBACK_REGISTRATION
type cfCallbackRegistration struct {
	Type     int32
	Callback uintptr
}

// CF_PLACEHOLDER_STANDARD_INFO without its trailing FileIdentity[1].
type cfPlaceholderStandardInfo struct {
	OnDiskDataSize     int64
	ValidatedDataSize  int64
	ModifiedDataSize   int64
	PropertiesSize     int64
	PinState           int32
	InSyncState        int32
	FileId             int64
	SyncRootFileId     int64
	FileIdentityLength uint32
}

// cfPlaceholderStandardIdentityOffset is where FileIdentity starts in
// CF_PLACEHOLDER_STANDARD_INFO (the struct above has 4 bytes of tail
// padding Go adds and C does not have at that point).
const cfPlaceholderStandardIdentityOffset = 60

// CF_SYNC_REGISTRATION
type cfSyncRegistration struct {
	StructSize             uint32
	ProviderName           *uint16
	ProviderVersion        *uint16
	SyncRootIdentity       unsafe.Pointer
	SyncRootIdentityLength uint32
	FileIdentity           unsafe.Pointer
	FileIdentityLength     uint32
	ProviderId             guid
}

// CF_SYNC_POLICIES
type cfSyncPolicies struct {
	StructSize            uint32
	HydrationPrimary      uint16
	HydrationModifier     uint16
	PopulationPrimary     uint16
	PopulationModifier    uint16
	InSync                uint32
	HardLink              int32
	PlaceholderManagement int32
}

// CF_PLATFORM_INFO
type cfPlatformInfo struct {
	BuildNumber       uint32
	RevisionNumber    uint32
	IntegrationNumber uint32
}
