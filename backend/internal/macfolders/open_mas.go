//go:build darwin && cgo && mas

package macfolders

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Foundation
#import <Foundation/Foundation.h>
#include <stdlib.h>
#include <string.h>

static NSMutableArray<NSURL *> *filexHeld;

// NULL when the folder is open; else what the system said, for free().
static char *filexOpenBookmark(const void *bytes, int length) {
	@autoreleasepool {
		NSData *data = [NSData dataWithBytes:bytes length:(NSUInteger)length];
		NSError *error = nil;
		BOOL stale = NO;
		NSURL *url = [NSURL URLByResolvingBookmarkData:data
			options:(NSURLBookmarkResolutionWithSecurityScope | NSURLBookmarkResolutionWithoutUI)
			relativeToURL:nil bookmarkDataIsStale:&stale error:&error];
		if (url == nil) {
			// One made without a scope opens in any process it is given to.
			url = [NSURL URLByResolvingBookmarkData:data
				options:NSURLBookmarkResolutionWithoutUI
				relativeToURL:nil bookmarkDataIsStale:&stale error:NULL];
		}
		if (url == nil) {
			// Domain and number only: the description names the folder.
			return strdup([[NSString stringWithFormat:@"%@ %ld", error.domain, (long)error.code] UTF8String]);
		}
		if (![url startAccessingSecurityScopedResource]) return strdup("the system refused it");
		if (filexHeld == nil) filexHeld = [NSMutableArray array];
		[filexHeld addObject:url];
		return NULL;
	}
}
*/
import "C"

import (
	"errors"
	"unsafe"
)

func openBookmark(data []byte) error {
	said := C.filexOpenBookmark(unsafe.Pointer(&data[0]), C.int(len(data)))
	if said == nil {
		return nil
	}
	defer C.free(unsafe.Pointer(said))
	return errors.New(C.GoString(said))
}
