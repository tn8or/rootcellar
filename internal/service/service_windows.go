// SPDX-License-Identifier: MPL-2.0

package service

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"

	"github.com/tn8or/rootcellar/internal/account"
	"github.com/tn8or/rootcellar/internal/datadir"
)

// New returns the Manager of this system.
func New() Manager {
	// Not from the environment, which a person can change for an administrator.
	programs, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return None{}
	}
	return winService{
		folder: filepath.Join(programs, "Rootcellar"), administrator: account.IsAdministrator, executable: os.Executable,
		makeFolder: makeProgramFolder, check: datadir.OnlyAdministrators, services: serviceManager(serviceName),
		rename: os.Rename, remove: os.RemoveAll, removeLater: removeLater, path: newComputerPath(), pause: pause, uptime: windows.DurationSinceBoot,
	}
}

// makeProgramFolder makes a folder that only administrators and SYSTEM can change, and that
// others can read. One that is there must be like that.
func makeProgramFolder(path string) error {
	sd, err := windows.SecurityDescriptorFromString("O:BAD:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;0x1200a9;;;BU)")
	if err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	if err := windows.CreateDirectory(name, &sa); err != nil && !errors.Is(err, fs.ErrExist) {
		return &os.PathError{Op: "mkdir", Path: path, Err: err}
	}
	return datadir.OnlyAdministrators(path)
}

func removeLater(path string) error {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	if err := windows.MoveFileEx(name, nil, windows.MOVEFILE_DELAY_UNTIL_REBOOT); err != nil {
		return &os.PathError{Op: "remove at the next restart", Path: path, Err: err}
	}
	return nil
}

// serviceManager is the service manager of Windows, for the service with this name.
type serviceManager string

// open opens the service with only the rights that are needed, as a person who is not an
// administrator has no others.
func (m serviceManager) open(rights uint32) (*mgr.Service, error) {
	name, err := windows.UTF16PtrFromString(string(m))
	if err != nil {
		return nil, err
	}
	manager, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return nil, err
	}
	defer windows.CloseServiceHandle(manager)
	h, err := windows.OpenService(manager, name, rights)
	if err != nil {
		return nil, err
	}
	return &mgr.Service{Name: string(m), Handle: h}, nil
}

func (m serviceManager) state() (winState, error) {
	s, err := m.open(windows.SERVICE_QUERY_STATUS | windows.SERVICE_QUERY_CONFIG)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return winState{}, nil
	} else if err != nil {
		return winState{}, fmt.Errorf("Windows does not tell about the service: %w", err)
	}
	defer s.Close()
	config, err := s.Config()
	if err != nil {
		return winState{}, fmt.Errorf("read the service: %w", err)
	}
	status, err := s.Query()
	if err != nil {
		return winState{}, fmt.Errorf("Windows does not tell how the service is: %w", err)
	}
	state := winState{installed: true}
	if state.command, err = windows.DecomposeCommandLine(config.BinaryPathName); err != nil {
		return winState{}, fmt.Errorf(`the service cannot be read: %w. "rootcellar uninstall" removes it`, err)
	}
	switch status.State {
	case svc.Stopped:
		state.crashed = status.Win32ExitCode == uint32(windows.ERROR_PROCESS_ABORTED)
		state.waits = status.Win32ExitCode == uint32(windows.ERROR_SERVICE_NEVER_STARTED) && config.StartType == mgr.StartAutomatic
	case svc.StartPending:
		state.phase = starting
	case svc.StopPending:
		state.phase = stopping
	default:
		state.phase = running
	}
	return state, nil
}

var errRestart = errors.New("Windows has not finished removing the old service. Close the window Services if it is open, or restart the computer, and try again")

func (m serviceManager) save(command []string, user string) error {
	access, err := serviceAccess(user)
	if err != nil {
		return err
	}
	manager, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer manager.Disconnect()
	config := mgr.Config{
		ServiceType: windows.SERVICE_WIN32_OWN_PROCESS, StartType: mgr.StartAutomatic, DelayedAutoStart: true, ErrorControl: mgr.ErrorNormal,
		BinaryPathName: windows.ComposeCommandLine(command), ServiceStartName: "LocalSystem",
		DisplayName: "Rootcellar", Description: "Makes encrypted backups of the folders in the configuration of Rootcellar.",
	}
	made := false
	s, err := manager.OpenService(string(m))
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		made = true
		s, err = manager.CreateService(string(m), command[0], config, command[1:]...)
	} else if err == nil {
		err = s.UpdateConfig(config)
	}
	if errors.Is(err, windows.ERROR_SERVICE_MARKED_FOR_DELETE) {
		err = errRestart
	}
	if s == nil {
		return err
	}
	defer s.Close()
	if err == nil {
		err = s.SetRecoveryActions([]mgr.RecoveryAction{{Type: mgr.ServiceRestart, Delay: restartAfter}}, 24*60*60)
	}
	if err == nil {
		// Without this, Windows may wait too short for restic to remove its shadow copy.
		limit := uint32(stopLimit / time.Millisecond) // SERVICE_PRESHUTDOWN_INFO
		err = windows.ChangeServiceConfig2(s.Handle, windows.SERVICE_CONFIG_PRESHUTDOWN_INFO, (*byte)(unsafe.Pointer(&limit)))
	}
	if err == nil {
		err = windows.SetSecurityInfo(s.Handle, windows.SE_SERVICE, windows.DACL_SECURITY_INFORMATION, nil, nil, access, nil)
	}
	if err != nil && made {
		s.Delete()
	}
	return err
}

// serviceAccess returns the usual access list of a service, where user, if not "", may also
// start and stop it. Whoever could change it could run any program as SYSTEM.
func serviceAccess(user string) (*windows.ACL, error) {
	list := "D:(A;;CCLCSWRPWPDTLOCRRC;;;SY)(A;;CCDCLCSWRPWPDTLOCRSDRCWDWO;;;BA)(A;;CCLCSWLOCRRC;;;IU)(A;;CCLCSWLOCRRC;;;SU)"
	if user != "" {
		sid, err := windows.StringToSid(user)
		if err != nil {
			return nil, fmt.Errorf("the person %q: %w", user, err)
		}
		list += "(A;;CCLCSWRPWPLOCRRC;;;" + sid.String() + ")"
	}
	sd, err := windows.SecurityDescriptorFromString(list)
	if err != nil {
		return nil, err
	}
	dacl, _, err := sd.DACL()
	return dacl, err
}

func (m serviceManager) delete() error {
	s, err := m.open(windows.DELETE)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return nil
	} else if err != nil {
		return err
	}
	defer s.Close()
	if err := s.Delete(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_MARKED_FOR_DELETE) {
		return fmt.Errorf("the service was not removed: %w", err)
	}
	return nil
}

// control opens the service to start or stop it.
func (m serviceManager) control(right uint32) (*mgr.Service, error) {
	s, err := m.open(right)
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return nil, errors.New("only the person who made the setup, or an administrator, can start and stop Rootcellar on this computer. " +
			`An administrator does it in PowerShell that is opened with "Run as administrator"`)
	}
	return s, err
}

func (m serviceManager) start() error {
	s, err := m.control(windows.SERVICE_START)
	if err != nil {
		return err
	}
	defer s.Close()
	switch err := s.Start(); {
	case err == nil, errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING):
		return nil
	case errors.Is(err, windows.ERROR_SERVICE_DISABLED):
		return errors.New(`the service is turned off in Windows. Open Services from the Start menu, find Rootcellar, and change its startup type to "Automatic (Delayed Start)"`)
	default:
		return fmt.Errorf("Windows did not start the service: %w", err)
	}
}

func (m serviceManager) stop() error {
	s, err := m.control(windows.SERVICE_STOP)
	if err != nil {
		return err
	}
	defer s.Close()
	_, err = s.Control(svc.Stop)
	if err != nil && !errors.Is(err, windows.ERROR_SERVICE_NOT_ACTIVE) && !errors.Is(err, windows.ERROR_SERVICE_CANNOT_ACCEPT_CTRL) {
		return fmt.Errorf("Windows did not stop the service: %w", err)
	}
	return nil
}

// Unshared tells whether path is on a drive letter that Windows only shows to its user, as
// for a network drive, and how to write it for the service, if that is known. user is the
// SID of the person whose folders are backed up, or "", as an administrator has other
// drives. A drive that this window does not see counts too, as it may be one of those.
func Unshared(path, user string) (better string, unshared bool) {
	drive := filepath.VolumeName(path)
	if len(drive) != 2 || drive[1] != ':' {
		return "", false
	}
	name, err := windows.UTF16PtrFromString(drive)
	if err != nil {
		return "", false
	}
	target := make([]uint16, windows.MAX_LONG_PATH)
	if _, err := windows.QueryDosDevice(name, &target[0], uint32(len(target))); err == nil {
		// As made by subst.
		if folder, ok := strings.CutPrefix(windows.UTF16ToString(target), `\??\`); ok {
			if share, ok := strings.CutPrefix(folder, `UNC\`); ok {
				folder = `\\` + share
			}
			return filepath.Join(folder, path[2:]), true
		}
	}
	root, err := windows.UTF16PtrFromString(drive + `\`)
	if err != nil {
		return "", false
	}
	kind := windows.GetDriveType(root)
	if kind != windows.DRIVE_REMOTE && kind != windows.DRIVE_NO_ROOT_DIR {
		return "", false
	}
	share := savedShare(drive[:1], user)
	if share == "" {
		return "", true
	}
	return share + path[2:], true
}

// savedShare returns the share that Windows connects to a drive letter when user logs in,
// or "".
func savedShare(letter, user string) string {
	root, path := registry.CURRENT_USER, `Network\`+letter
	if user != "" {
		root, path = registry.USERS, user+`\`+path
	}
	key, err := registry.OpenKey(root, path, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer key.Close()
	share, _, _ := key.GetStringValue("RemotePath")
	return share
}
