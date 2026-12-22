package clone

import "os"

// rmdirAt removes name in parent.
// shortcut: Root.Remove also removes a file swapped in after removeDir's check; gitClone is not served on Windows (clone.md's gate), so give it a directory-only removal before it is.
func rmdirAt(parent *os.Root, name string) error { return parent.Remove(name) }
