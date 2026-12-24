//go:build dbtest

package seed

// SetAfterFreshCheck installs the test hook and returns a restore function.
func SetAfterFreshCheck(f func()) (restore func()) {
	prev := afterFreshCheck
	afterFreshCheck = f
	return func() { afterFreshCheck = prev }
}
