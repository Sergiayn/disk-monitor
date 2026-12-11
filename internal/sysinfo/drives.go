package sysinfo

// LogicalDrive describes a Windows logical drive discovered in read-only mode.
type LogicalDrive struct {
	Root       string
	DriveType  string
	FileSystem string
	Label      string
}
