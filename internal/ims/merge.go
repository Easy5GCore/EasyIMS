package ims

import "github.com/paulmataruso/easyims/internal/textmerge"

// merge3 is textmerge.Merge3: ours is the live file with the admin's edits,
// theirs EasyIMS's new rendering.
func merge3(base, ours, theirs string) (string, []string) {
	return textmerge.Merge3(base, ours, theirs)
}
