package storage

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
)

// RapidUpload is the result reported by a driver that confirmed a cloud-side hit.
const RapidUpload = "rapid_upload"

// TempName keeps staging and backup names independent of the destination name
// length.
func TempName(suffix string) string {
	buffer := make([]byte, 16)
	if _, err := rand.Read(buffer); err != nil {
		return ".taosync-temp" + suffix
	}
	return ".taosync-" + hex.EncodeToString(buffer) + suffix
}

// StreamTransfer copies one file between drivers through a bounded pipe. It is
// the portable fallback for backends without a native copy API.
//
// Error priority mirrors the frozen helper: an external cancellation wins over
// a destination-side length error, a source failure is preferred over the
// destination observing the internal stop, and a destination that returned
// successfully has committed.
func StreamTransfer(ctx context.Context, source Driver, sourcePath string, destination Driver, destinationPath string, size *int64, progress Progress) error {
	if err := CheckCancel(ctx); err != nil {
		return err
	}
	transferCtx, stop := context.WithCancel(ctx)
	defer stop()

	reader, writer := io.Pipe()
	sourceErr := make(chan error, 1)
	go func() {
		err := source.Download(transferCtx, sourcePath, writer, nil)
		writer.CloseWithError(err)
		sourceErr <- err
	}()

	_, destinationErr := destination.Upload(transferCtx, destinationPath, reader, size, progress)
	if destinationErr != nil {
		stop()
	}
	_ = reader.CloseWithError(errors.New("destination closed"))
	sourceFailure := <-sourceErr
	stop()

	if ctx.Err() != nil {
		return ErrCancelled
	}
	if destinationErr == nil {
		if sourceFailure == nil || errors.Is(sourceFailure, ErrCancelled) {
			return nil
		}
		return sourceFailure
	}
	if errors.Is(destinationErr, ErrCancelled) {
		if sourceFailure != nil && !errors.Is(sourceFailure, ErrCancelled) {
			return sourceFailure
		}
		return ErrCancelled
	}
	return destinationErr
}

// Copy uses a native copy when the source offers one and falls back to a stream.
func Copy(ctx context.Context, source Driver, sourcePath string, destination Driver, destinationPath string, size *int64, progress Progress) error {
	if copier, ok := source.(interface {
		CopyTo(ctx context.Context, destination Driver, sourcePath, destinationPath string, size *int64, progress Progress) error
	}); ok && source == destination {
		return copier.CopyTo(ctx, destination, sourcePath, destinationPath, size, progress)
	}
	return StreamTransfer(ctx, source, sourcePath, destination, destinationPath, size, progress)
}

// Move relocates a file, preferring a native backend move and otherwise copying
// then deleting the source.
func Move(ctx context.Context, source Driver, sourcePath string, destination Driver, destinationPath string, size *int64, progress Progress) error {
	if relocator, ok := source.(Relocator); ok && source == destination {
		if err := relocator.Move(ctx, sourcePath, destinationPath, size, progress); err == nil {
			return nil
		} else if !errors.Is(err, ErrNotImplemented) {
			return err
		}
	}
	if err := Copy(ctx, source, sourcePath, destination, destinationPath, size, progress); err != nil {
		return err
	}
	return source.Delete(ctx, sourcePath)
}

// Rename renames one entry inside a driver, preferring the native rename.
func Rename(ctx context.Context, driver Driver, path, name string, progress Progress) error {
	parent, _ := SplitPath(path)
	target, err := ChildPath(parent, name)
	if err != nil {
		return err
	}
	if relocator, ok := driver.(Relocator); ok {
		if err := relocator.Rename(ctx, path, name); err == nil {
			return nil
		} else if !errors.Is(err, ErrNotImplemented) {
			return err
		}
	}
	var size *int64
	if entry, err := driver.FileMetadata(ctx, path); err == nil {
		value := entry.SizeOrZero()
		size = &value
	}
	return Move(ctx, driver, path, driver, target, size, progress)
}
