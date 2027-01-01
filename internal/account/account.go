// SPDX-License-Identifier: MPL-2.0

// Package account is about the people who have an account on this computer.
package account

import "os"

// Person is somebody with an account.
type Person struct {
	ID   string // the SID on Windows, and "" elsewhere
	Name string // as Windows shows it; "" elsewhere
	Home string
}

// Current returns the person who runs the program.
func Current() (Person, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Person{}, err
	}
	p, err := current()
	p.Home = home
	return p, err
}
