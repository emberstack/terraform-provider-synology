//go:build !unix

package dsm

// ownDirectory reports true: the temporary directory is the user's own here.
func ownDirectory(string) bool {
	return true
}
