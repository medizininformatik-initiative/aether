package testhelpers

import "os"

// CountingStateFileOps wraps the default file ops and fails the Nth WriteFile call.
type CountingStateFileOps struct {
	WriteCount int
	FailOnNth  int
	FailErr    error
}

func (c *CountingStateFileOps) WriteFile(name string, data []byte, perm os.FileMode) error {
	c.WriteCount++
	if c.WriteCount == c.FailOnNth {
		return c.FailErr
	}
	return os.WriteFile(name, data, perm)
}

func (c *CountingStateFileOps) Rename(oldpath, newpath string) error {
	return os.Rename(oldpath, newpath)
}

func (c *CountingStateFileOps) Remove(name string) error { return os.Remove(name) }
