// SPDX-License-Identifier: MPL-2.0

package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"
)

// prompter asks a person, or reads the answers from a pipe.
type prompter struct {
	in       *bufio.Reader
	terminal int // its file descriptor, or -1
	out      io.Writer
}

func newPrompter(in io.Reader, out io.Writer) *prompter {
	p := &prompter{in: bufio.NewReader(in), terminal: -1, out: out}
	if f, ok := in.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		p.terminal = int(f.Fd())
	}
	return p
}

// ask returns the line that is typed, without its line break.
func (p *prompter) ask(ctx context.Context, question string) (string, error) {
	return p.read(ctx, question, func() (string, error) {
		line, err := p.in.ReadString('\n')
		if errors.Is(err, io.EOF) && line != "" {
			err = nil // the last line of a pipe
		}
		return strings.TrimRight(line, "\r\n"), err
	})
}

// askSecret is ask, but a terminal does not show what is typed.
func (p *prompter) askSecret(ctx context.Context, question string) (string, error) {
	if p.terminal < 0 {
		return p.ask(ctx, question)
	}
	before, err := term.GetState(p.terminal)
	if err != nil {
		return "", err
	}
	answer, err := p.read(ctx, question, func() (string, error) {
		b, err := term.ReadPassword(p.terminal)
		return string(b), err
	})
	fmt.Fprintln(p.out)
	if ctx.Err() != nil {
		term.Restore(p.terminal, before) // it is still being read
	}
	return answer, err
}

// yes asks for the whole word, so that nobody approves something by habit.
func (p *prompter) yes(ctx context.Context, question string) (bool, error) {
	answer, err := p.ask(ctx, question+` Type "yes" if so: `)
	return strings.EqualFold(strings.TrimSpace(answer), "yes"), err
}

// read gives up when ctx ends, although nothing can stop the reading itself.
func (p *prompter) read(ctx context.Context, question string, read func() (string, error)) (string, error) {
	fmt.Fprint(p.out, question)
	type answer struct {
		text string
		err  error
	}
	answers := make(chan answer, 1)
	go func() {
		text, err := read()
		answers <- answer{text, err}
	}()
	select {
	case a := <-answers:
		if errors.Is(a.err, io.EOF) {
			a.err = errNoAnswer
		}
		return a.text, a.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

var errNoAnswer = errors.New("there was no answer to the question")
