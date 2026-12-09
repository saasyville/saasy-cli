// Package charter reads a project's charter: the third repo of a project,
// which says who its Builders are and what they may do. It is the only
// reader of that repo.
//
// A charter is read from the commit its clone is on, through git, and never
// from the files in its folder: an edit nobody committed can then not take
// effect. A command opens the charter once and uses that one commit for
// everything it does. The clone moves forward to its origin's commit or stays
// where it is; it is never merged. Only the Chief writes it: `saasy charter
// sync` checks the files on disk, commits them, and pushes.
//
// Every git call goes through vcs, on its hardened path, after the clone's
// own git config has been held to the keys saasy expects there
// (vcs.Repo.CheckOwnConfig).
package charter
