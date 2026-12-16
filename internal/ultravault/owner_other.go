//go:build !unix

package ultravault

import "os"

func keepOwner(*os.File, string) error { return nil }

func inheritOwner(string) {}
