package commands

import "slices"

// CommandOf is the command that args run, such as "pr list", or "ghm" for
// args that name none.
func CommandOf(args []string) string {
	cmd, _, err := newRoot(&app{}).Find(args)
	if err != nil || !cmd.HasParent() {
		return "ghm"
	}
	return cmd.CommandPath()[len("ghm "):]
}

// CommandNames are the commands that do something, sorted.
func CommandNames() []string {
	var names []string
	for name := range runnable(newRoot(&app{})) {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}
