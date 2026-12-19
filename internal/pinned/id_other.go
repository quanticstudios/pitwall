//go:build !linux && !darwin && !windows

package pinned

import "os"

var errNoID = errorf("unsupported", "pitwall binds folder identities only on Linux, macOS and Windows")

const birthTimes = true

func plain(*os.Root) bool { return false }

func rawIDOf(*os.File) (ID, error)         { return ID{}, errNoID }
func rawIDAt(*os.File, string) (ID, error) { return ID{}, errNoID }

// IDOf is unsupported here.
func IDOf(*os.File) (ID, error) { return ID{}, errNoID }

// IDAt is unsupported here.
func IDAt(*os.File, string) (ID, error) { return ID{}, errNoID }

func links(*os.File) (uint64, error) { return 0, errNoID }
