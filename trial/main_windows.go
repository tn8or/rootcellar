// Trial for ROOT-5: a service that runs one command and writes what it said to a file.
package main

import (
	"os"
	"os/exec"

	"golang.org/x/sys/windows/svc"
)

type service struct{}

func (service) Execute(_ []string, r <-chan svc.ChangeRequest, s chan<- svc.Status) (bool, uint32) {
	s <- svc.Status{State: svc.Running}
	out, err := os.Create(os.Args[1])
	if err != nil {
		return true, 1
	}
	cmd := exec.Command(os.Args[2], os.Args[3:]...)
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Run(); err != nil {
		out.WriteString("ended with " + err.Error() + "\n")
	}
	out.Close()
	os.WriteFile(os.Args[1]+".done", nil, 0o600)
	return false, 0
}

func main() { svc.Run("rootcellar-trial", service{}) }
