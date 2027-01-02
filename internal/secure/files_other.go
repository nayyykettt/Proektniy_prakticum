//go:build !unix

package secure

import "os"

// Non-Unix local ACLs remain managed by the OS; ordinary files only.
func singleLink(info os.FileInfo) bool { return info.Mode().IsRegular() }
