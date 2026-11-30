package apisrv

import (
	"bytes"
	"encoding/base64"
	"image/png"
	"strings"
	"testing"
)

// The frozen service rendered the authorization URL with Python qrcode (error correction
// level M, box_size 10, border 4, so a 33 module code came out as 410x410 pixels). The Go
// replacement must stay a real, scannable PNG data URL instead of a placeholder image.
func TestQRDataURLRendersTheAuthorizationURLAsPNG(t *testing.T) {
	target := "https://www.aliyundrive.com/o/oauth/authorize?sid=sid-value"
	dataURL, err := qrDataURL(target)
	if err != nil {
		t.Fatal(err)
	}
	const prefix = "data:image/png;base64,"
	if !strings.HasPrefix(dataURL, prefix) {
		t.Fatalf("data URL prefix = %q", dataURL[:min(len(dataURL), 32)])
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(dataURL, prefix))
	if err != nil {
		t.Fatalf("payload is not base64: %v", err)
	}
	image, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("payload is not a PNG: %v", err)
	}
	if bounds := image.Bounds(); bounds.Dx() != 480 || bounds.Dy() != 480 {
		t.Fatalf("rendered size = %v, want 480x480", bounds)
	}
}
