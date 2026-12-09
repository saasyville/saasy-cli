//go:build linux

package policy

// caseless is false on Linux, whose volumes mind the case of a name.
func caseless(string) (bool, error) { return false, nil }

// diskSpelling is path as it is: on a volume that minds case, a name that is
// there is spelled as its disk keeps it.
func diskSpelling(path string) (string, error) { return path, nil }
