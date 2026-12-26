package filestation

import (
	"bytes"
	"context"
	"crypto/md5" //nolint:gosec // DSM's digest, used to detect drift, not for security
	"encoding/hex"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/emberstack/terraform-provider-synology/internal/client"
	dsmfilestation "github.com/emberstack/terraform-provider-synology/internal/dsm/filestation"
	"github.com/emberstack/terraform-provider-synology/internal/kit"
)

// digestThreshold is the size above which a file is compared by DSM's MD5
// instead of a download: an MD5 task costs two calls and a wait, so it is
// cheaper only for large files.
const digestThreshold = 1 << 20

// md5Budget bounds one MD5 task. It is a variable so that a test can shorten
// it.
var md5Budget = 60 * time.Second

// md5Hex returns the lowercase hex MD5 digest of b.
func md5Hex(b []byte) string {
	sum := md5.Sum(b) //nolint:gosec // see the import
	return hex.EncodeToString(sum[:])
}

// fileHolds reports whether the file e DSM holds has exactly the bytes want:
// by size first, then by download at or under digestThreshold, by DSM's MD5
// above it.
func fileHolds(ctx context.Context, c *client.Client, e dsmfilestation.Entry, want []byte) (bool, error) {
	if e.Size != nil && *e.Size != int64(len(want)) {
		return false, nil
	}

	if e.Size != nil && *e.Size > digestThreshold {
		sum, err := dsmfilestation.MD5(ctx, c, e.Path, md5Budget)
		return sum == md5Hex(want), err
	}

	got, err := dsmfilestation.Download(ctx, c, e.Path)
	if err != nil {
		return false, err
	}

	return bytes.Equal(got, want), nil
}

// fileDigest returns DSM's MD5 of the file e: by download at or under
// digestThreshold, by an MD5 task above it.
func fileDigest(ctx context.Context, c *client.Client, e dsmfilestation.Entry) (string, error) {
	if e.Size != nil && *e.Size > digestThreshold {
		return dsmfilestation.MD5(ctx, c, e.Path, md5Budget)
	}

	got, err := dsmfilestation.Download(ctx, c, e.Path)
	if err != nil {
		return "", err
	}

	return md5Hex(got), nil
}

// checkFileSize reports a file over the transfer limit, which the provider
// does not read. The download itself is bounded for one whose size DSM does
// not report.
func checkFileSize(e dsmfilestation.Entry, diags *diag.Diagnostics) bool {
	if e.Size != nil && *e.Size > client.MaxTransferBytes {
		diags.AddError("File too large", fmt.Sprintf("%q is larger than the %s the provider manages.", e.Path, client.SizeText(client.MaxTransferBytes)))
		return false
	}

	return true
}

// writeNewFile uploads content as the new file p, refusing a path that
// exists, and reads it back. It returns the entry to save, or nil when nothing
// is saved; an entry returned with an error in diags is saved tainted.
func writeNewFile(ctx context.Context, c *client.Client, p string, content []byte, parents bool, diags *diag.Diagnostics) *dsmfilestation.Entry {
	existing, found, err := dsmfilestation.Stat(ctx, c, p)
	if err != nil {
		kit.AddError(diags, "Reading DSM before creating the file", err)
		return nil
	}

	if found {
		diags.AddAttributeError(path.Root("path"), "Path already exists", existsDetail(p, existing.IsDir))
		return nil
	}

	skipped, err := dsmfilestation.Upload(ctx, c, p, content, false, parents)

	switch {
	case err == nil && skipped:
		diags.AddAttributeError(path.Root("path"), "Path already exists",
			fmt.Sprintf("A file appeared at %q while this one was being created, and DSM left it alone. The provider never adopts an existing file; import it with an import block instead.", p))

		return nil
	case client.ErrorCode(err) == dsmfilestation.CodeNotFound:
		diags.AddAttributeError(path.Root("path"), "Parent folder is missing", parentMissingDetail(p))
		return nil
	case client.ErrorCode(err) == dsmfilestation.CodeExists:
		diags.AddAttributeError(path.Root("path"), "Path already exists", existsDetail(p, false))
		return nil
	case err != nil && !client.OutcomeUnknown(err):
		// A refusal stored nothing of ours. Whatever is at the path now
		// belongs to someone else: report it, never take it over.
		kit.AddError(diags, "Creating DSM file", err)
		return nil
	}

	// The upload worked or its outcome is unknown: the file DSM holds now
	// decides.
	e, matches, readErr := verify(ctx, c, p, content)

	switch {
	case readErr != nil:
		if err != nil {
			kit.AddError(diags, "Creating DSM file", err)
			kit.AddError(diags, "Reading DSM file after create", readErr)
		} else {
			kit.CreatedUnread(diags, "file", p, readErr)
		}

		return nil
	case e == nil:
		if err != nil {
			kit.AddError(diags, "Creating DSM file", err)
		} else {
			diags.AddError("DSM accepted the upload, but the file did not appear", fmt.Sprintf("No file appeared at %q.", p))
		}

		return nil
	case matches:
		if err != nil {
			kit.AddWarning(diags, "DSM reported an error, but the file was stored as configured", err)
		}
	default:
		// Saved, so that the next apply replaces it rather than leaving it.
		if err != nil {
			kit.AddError(diags, "Creating DSM file", err)
		}

		diags.AddError("DSM did not store the file as configured",
			fmt.Sprintf("The file at %q reads back differently from the configuration. It is saved as tainted, and the next apply replaces it.", p))
	}

	return e
}

// rewriteFile writes content over the file p unless DSM holds it already, and
// reads it back. It returns the entry to save, or nil when state keeps what it
// had.
func rewriteFile(ctx context.Context, c *client.Client, p string, content []byte, diags *diag.Diagnostics) *dsmfilestation.Entry {
	e, found, err := dsmfilestation.Stat(ctx, c, p)
	if err != nil {
		kit.AddError(diags, "Reading DSM file before update", err)
		return nil
	}

	if !found && refuseUnlessShareThere(ctx, c, p, "updated", diags) {
		return nil
	}

	if !found || e.IsDir {
		diags.AddError("File is missing on DSM", fmt.Sprintf("DSM has no file at %q. Refresh to see what Terraform plans next.", p))
		return nil
	}

	// A configuration that only moved the same bytes to another attribute,
	// as after an import, writes nothing.
	same, err := fileHolds(ctx, c, e, content)
	if err != nil {
		kit.AddError(diags, "Reading DSM file before update", err)
		return nil
	}

	if same {
		return &e
	}

	_, writeErr := dsmfilestation.Upload(ctx, c, p, content, true, false)

	updated, matches, readErr := verify(ctx, c, p, content)

	switch {
	case readErr != nil:
		if writeErr != nil {
			kit.AddError(diags, "Updating DSM file", writeErr)
		}

		kit.AddError(diags, "Reading DSM file after update", readErr)
	case updated == nil:
		if writeErr != nil {
			kit.AddError(diags, "Updating DSM file", writeErr)
		}

		diags.AddError("File is missing on DSM after the update", fmt.Sprintf("DSM has no file at %q.", p))
	case matches:
		if writeErr != nil {
			kit.AddWarning(diags, "DSM reported an error, but the file was stored as configured", writeErr)
		}

		return updated
	case writeErr != nil:
		kit.AddError(diags, "Updating DSM file", writeErr)
	default:
		diags.AddError("DSM did not store the file as configured", fmt.Sprintf("The file at %q reads back differently from the configuration.", p))
	}

	return nil
}

// verify reads the file at p back and compares it with want. It returns a nil
// entry when nothing is there, and an error when a folder is.
func verify(ctx context.Context, c *client.Client, p string, want []byte) (*dsmfilestation.Entry, bool, error) {
	e, found, err := dsmfilestation.Stat(ctx, c, p)
	if err != nil || !found {
		return nil, false, err
	}

	if e.IsDir {
		return nil, false, kit.Problemf("a folder is at %q, where the file should be", p)
	}

	matches, err := fileHolds(ctx, c, e, want)
	if err != nil {
		return nil, false, err
	}

	return &e, matches, nil
}

// deleteFile deletes the file p, created at recorded, and confirms it is
// gone.
func deleteFile(ctx context.Context, data *kit.ProviderData, p string, recorded types.String, diags *diag.Diagnostics) {
	c := data.Client

	e, found, err := dsmfilestation.Stat(ctx, c, p)
	if err != nil {
		kit.AddError(diags, "Reading DSM file before delete", err)
		return
	}

	if !found {
		refuseWhileUnavailable(ctx, c, p, diags)
		return
	}

	if e.IsDir {
		diags.AddError("A folder is where the file was", fmt.Sprintf("%q is a folder on DSM, not a file, so it is not deleted.", p))
		return
	}

	if !refuseAnotherObject(e, recorded, "file", diags) {
		return
	}

	// DSM reports success for a missing path too, so only a read decides.
	kit.Settle(ctx, diags, kit.Write{
		Summary: "Deleting DSM file",
		Err:     dsmfilestation.Delete(ctx, c, p),
		Budget:  data.Budget(readBackBudget),
		Done: func(ctx context.Context) (bool, error) {
			_, found, err := dsmfilestation.Stat(ctx, c, p)
			return !found, err
		},
		NotStored: fmt.Sprintf("File %q is still there.", p),
	})
}
