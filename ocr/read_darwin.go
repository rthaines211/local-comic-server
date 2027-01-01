//go:build darwin && cgo

package ocr

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Foundation -framework CoreGraphics -framework ImageIO -framework Vision
#include <stdlib.h>
#import <Foundation/Foundation.h>
#import <ImageIO/ImageIO.h>
#import <Vision/Vision.h>

// The lines of text in a PNG, from the top down. NULL when it can't be read; then why says
// the reason. The caller frees both.
static char *lcsReadText(const void *png, size_t size, char **why) {
	@autoreleasepool {
		NSData *data = [NSData dataWithBytesNoCopy:(void *)png length:size freeWhenDone:NO];
		CGImageSourceRef source = CGImageSourceCreateWithData((__bridge CFDataRef)data, NULL);
		CGImageRef image = source ? CGImageSourceCreateImageAtIndex(source, 0, NULL) : NULL;
		if (source) CFRelease(source);
		if (!image) {
			*why = strdup("macOS can't open the picture");
			return NULL;
		}
		VNRecognizeTextRequest *request = [[VNRecognizeTextRequest alloc] init];
		request.recognitionLevel = VNRequestTextRecognitionLevelAccurate;
		VNImageRequestHandler *handler = [[VNImageRequestHandler alloc] initWithCGImage:image options:@{}];
		NSError *error = nil;
		BOOL ok = [handler performRequests:@[ request ] error:&error];
		CGImageRelease(image);
		if (!ok) {
			*why = strdup(error.localizedDescription.UTF8String ?: "macOS can't read the text");
			return NULL;
		}
		NSArray<VNRecognizedTextObservation *> *found = [request.results sortedArrayUsingComparator:
			^NSComparisonResult(VNRecognizedTextObservation *a, VNRecognizedTextObservation *b) {
				// Its zero is at the bottom.
				CGFloat ya = CGRectGetMaxY(a.boundingBox), yb = CGRectGetMaxY(b.boundingBox);
				return ya == yb ? NSOrderedSame : ya > yb ? NSOrderedAscending : NSOrderedDescending;
			}];
		NSMutableArray<NSString *> *lines = [NSMutableArray array];
		for (VNRecognizedTextObservation *one in found) {
			VNRecognizedText *best = [one topCandidates:1].firstObject;
			if (best) [lines addObject:best.string];
		}
		return strdup([lines componentsJoinedByString:@"\n"].UTF8String ?: "");
	}
}
*/
import "C"

import (
	"errors"
	"io"
	"unsafe"
)

// visionAtOnce is how many pages macOS reads at a time: each already uses several cores,
// and more at once only take memory.
var visionAtOnce = make(chan struct{}, 2)

// ReadPage is the text on a page, read by macOS itself. tesseract isn't in LCS, the app.
func ReadPage(img io.Reader) (string, error) {
	raw, err := io.ReadAll(img)
	if err != nil {
		return "", err
	}
	visionAtOnce <- struct{}{}
	defer func() { <-visionAtOnce }()
	picture, err := pngForOCR(raw)
	if err != nil {
		return "", err
	}
	data := C.CBytes(picture)
	defer C.free(data)
	var why *C.char
	text := C.lcsReadText(data, C.size_t(len(picture)), &why)
	if text == nil {
		defer C.free(unsafe.Pointer(why))
		return "", errors.New(C.GoString(why))
	}
	defer C.free(unsafe.Pointer(text))
	return C.GoString(text), nil
}
