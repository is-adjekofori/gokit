package mkit

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

type promptResolver struct {
	scanner *bufio.Scanner
	out     io.Writer
}

// NewPromptResolver returns an interactive terminal [RenameResolver] that
// presents numbered multi-choice prompts on out and reads selections from in.
// Pressing Enter without input selects [0] (Dropped).
func NewPromptResolver(in io.Reader, out io.Writer) RenameResolver {
	return &promptResolver{
		scanner: bufio.NewScanner(in),
		out:     out,
	}
}

func (p *promptResolver) ResolveTableRename(oldName string, candidates []string) (string, bool, error) {
	header := fmt.Sprintf(
		"\nTable %q is no longer present, and new tables were found.\nWas table %q dropped or renamed?",
		oldName, oldName,
	)
	dropLabel := fmt.Sprintf("Dropped (DROP TABLE %q)", oldName)
	return p.prompt(header, dropLabel, candidates)
}

func (p *promptResolver) ResolveColumnRename(table, oldName string, candidates []string) (string, bool, error) {
	header := fmt.Sprintf(
		"\nTable %q: column %q is no longer present, and new columns were found.\nWas column %q dropped or renamed?",
		table, oldName, oldName,
	)
	dropLabel := fmt.Sprintf("Dropped (DROP COLUMN %q)", oldName)
	return p.prompt(header, dropLabel, candidates)
}

func (p *promptResolver) prompt(header, dropLabel string, candidates []string) (string, bool, error) {
	for {
		fmt.Fprintln(p.out, header)
		fmt.Fprintf(p.out, "  [0] %s\n", dropLabel)
		for i, cand := range candidates {
			fmt.Fprintf(p.out, "  [%d] Renamed to %q\n", i+1, cand)
		}
		fmt.Fprint(p.out, "Choice [0]: ")

		if !p.scanner.Scan() {
			if err := p.scanner.Err(); err != nil {
				return "", false, fmt.Errorf("mkit: read prompt input: %w", err)
			}
			return "", false, errors.New("mkit: prompt cancelled (EOF)")
		}

		input := strings.TrimSpace(p.scanner.Text())
		if input == "" || input == "0" {
			return "", false, nil
		}

		choice, err := strconv.Atoi(input)
		if err != nil || choice < 0 || choice > len(candidates) {
			fmt.Fprintf(p.out, "Invalid choice %q. Enter a number between 0 and %d.\n", input, len(candidates))
			continue
		}
		return candidates[choice-1], true, nil
	}
}
