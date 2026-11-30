package apisrv

import (
	"encoding/base64"

	qrcode "github.com/skip2/go-qrcode"
)

// qrDataURL renders the authorization URL as a PNG data URL the clients can display.
func qrDataURL(value string) (string, error) {
	png, err := qrcode.Encode(value, qrcode.Medium, 480)
	if err != nil {
		return "", err
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(png), nil
}
