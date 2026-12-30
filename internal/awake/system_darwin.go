// SPDX-License-Identifier: MPL-2.0

package awake

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// onMains tells whether there is mains power, also if the system does not say.
func onMains() bool {
	out, err := exec.Command("/usr/bin/pmset", "-g", "batt").Output()
	return err != nil || !strings.Contains(string(out), "'Battery Power'")
}

// hold uses the system's own tool, as the program is built without C. The tool ends by
// itself if this program is killed.
func hold() (release func(), err error) {
	cmd := exec.Command("/usr/bin/caffeinate", "-i", "-w", strconv.Itoa(os.Getpid()))
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return func() {
		cmd.Process.Kill()
		cmd.Wait()
	}, nil
}
