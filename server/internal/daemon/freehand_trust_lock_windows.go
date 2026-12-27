//go:build windows

package daemon

// lockFreehandSettings is a no-op on Windows: Freehand is macOS/Linux only
// (its docs list native Windows as "coming soon"), so no task can reach this
// code there today. It exists so the package keeps building for the Windows
// CLI.
func lockFreehandSettings(string) (func(), error) {
	return func() {}, nil
}
