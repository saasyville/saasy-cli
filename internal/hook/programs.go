package hook

import (
	"errors"
	"slices"
)

// Programs are the programs a shell command line runs, by their names, as
// the guard reads it (readShell, program): each command's program word, one
// inside $(...) among them, and those of the script a shell is given with -c
// (Codex's own wrapper, `/bin/zsh -lc '<script>'`), read in its turn. A word
// in another command's arguments, or a here-document's text, runs nothing,
// so `saasy bridge ticket_comment` whose text says `uname -a` runs saasy
// alone. For a test that reads what a session ran.
func Programs(line string) ([]string, error) {
	return programsIn(line, 0)
}

func programsIn(line string, depth int) ([]string, error) {
	if depth > maxNesting {
		return nil, errors.New("its shells' scripts are nested deeper than the guard reads")
	}
	cmds, err := readShell(line)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, c := range cmds {
		prog, toks, _ := program(c)
		if prog == "" {
			continue
		}
		out = append(out, prog)
		if !slices.Contains([]string{"sh", "bash", "zsh", "dash"}, prog) {
			continue
		}
		for i := 1; i+1 < len(toks); i++ {
			if flag := toks[i]; len(flag) > 1 && flag[0] == '-' && flag[len(flag)-1] == 'c' {
				inner, err := programsIn(toks[i+1], depth+1)
				if err != nil {
					return nil, err
				}
				out = append(out, inner...)
				break
			}
		}
	}
	return out, nil
}
