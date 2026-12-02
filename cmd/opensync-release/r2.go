package main

import (
	"context"
	"fmt"
	"os"

	"opensync/internal/objstore"
	"opensync/internal/releasechecks"
)

// objectClient builds the store client. It is a variable so a test can point the
// subcommand at an in-process fake store with a self-signed certificate.
var objectClient = func(endpoint, bucket, key, secret string) (*objstore.Client, error) {
	return objstore.New(endpoint, bucket, key, secret)
}

// runR2 uploads the dist directory to the R2 mirror and prunes old releases.
// Credentials come from the same R2_* environment variables as before.
func runR2(args []string) error {
	receiptPath := ""
	for index := 0; index < len(args); index++ {
		if args[index] != "--receipt" {
			continue
		}
		if index+1 >= len(args) {
			return fmt.Errorf("usage: opensync-release r2 <directory> <version> [--receipt <path>]")
		}
		receiptPath = args[index+1]
		args = append(append([]string{}, args[:index]...), args[index+2:]...)
		index--
	}
	if len(args) != 2 {
		return fmt.Errorf("usage: opensync-release r2 <directory> <version> [--receipt <path>]")
	}
	client, err := objectClient(
		os.Getenv("R2_ENDPOINT"),
		os.Getenv("R2_BUCKET"),
		os.Getenv("R2_ACCESS_KEY_ID"),
		os.Getenv("R2_SECRET_ACCESS_KEY"),
	)
	if err != nil {
		return err
	}
	result, err := releasechecks.Publish(context.Background(), releasechecks.PublishOptions{
		DistDir:     args[0],
		Version:     args[1],
		Client:      client,
		BasePrefix:  releasechecks.BasePrefix,
		KeepStable:  releasechecks.KeepStable,
		KeepDev:     releasechecks.KeepDev,
		ReceiptPath: receiptPath,
		Out:         os.Stdout,
	})
	if err != nil {
		return err
	}
	fmt.Printf("Published %d files under %s, pruned %d prefixes\n",
		len(result.Uploaded), result.Prefix, len(result.Pruned))
	return nil
}
