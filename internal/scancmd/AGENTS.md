# Testing internal/scancmd

The root `AGENTS.md`'s section on testing comes first; this is the package's own detail.

- `saasy scan`'s tests run the command through `cli.Fail`, as `main` does, and hold its exit status: 1 on a hit or a problem of the allow-list, a list that does not parse among them; 2 on a scan that could not be made, a list whose read failed among them.
- The command reads the studio's list from the project's studio folder under the config root, and a missing folder is a scan that could not be made: a fixture's world makes the folder (`scanWorld`, `listWorld`), and its charter sets `old_id_forms` where a test looks for the numbered forms.
