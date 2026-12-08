package koloipc

import (
	"crypto/rand"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

// pipe returns the parent's and the child's ends of a pipe; the parent reads from it when parentReads is set.
// Anonymous pipes have no deadlines on Windows, so it is a one-instance named pipe for the current user, opened
// for overlapped I/O on the parent's end only: a child expects synchronous standard handles.
func pipe(parentReads bool) (parent, child *os.File, err error) {
	sddl, err := pipeSDDL()
	if err != nil {
		return nil, nil, err
	}
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return nil, nil, err
	}
	name := `\\.\pipe\koloipc-stdio-` + rand.Text()
	path, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, nil, err
	}
	access, childAccess := uint32(windows.PIPE_ACCESS_OUTBOUND), uint32(windows.GENERIC_READ)
	if parentReads {
		access, childAccess = windows.PIPE_ACCESS_INBOUND, windows.GENERIC_WRITE
	}
	sa := &windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(*sa))
	h, err := windows.CreateNamedPipe(path, access|windows.FILE_FLAG_OVERLAPPED|windows.FILE_FLAG_FIRST_PIPE_INSTANCE,
		windows.PIPE_TYPE_BYTE|windows.PIPE_WAIT|windows.PIPE_REJECT_REMOTE_CLIENTS, 1, pipeBuffer, pipeBuffer, 0, sa)
	if err != nil {
		return nil, nil, err
	}
	c, err := windows.CreateFile(path, childAccess, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		windows.CloseHandle(h)
		return nil, nil, err
	}
	return os.NewFile(uintptr(h), name), os.NewFile(uintptr(c), name), nil
}
