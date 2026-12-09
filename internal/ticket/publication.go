package ticket

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/saasyville/saasy-cli/internal/safefs"
)

// The project's publications: one record for each merge `saasy publish`
// published to a public repository, naming the commit there that holds its
// tree, or the later merge's tree a person's --through published over it,
// under publications/ at the root of the records beside tickets/ and runs/,
// each named for the public repository it went to and the private merge it
// published (PublicationPath). The next publication reads those of the
// charter's public repository alone, to find the merges not yet published
// there and the public commit that repository must be at, so that a charter
// whose [mirror] moves from one public repository to another starts the other
// afresh, and one merge is published once to each.
// The store's scan reads tickets/ and runs/ alone, so the index never sees
// them, and the take from the Architect's clone changes tickets/ alone, so no
// session writes one.

// PublicationsDir is the folder of the publications, relative to the records
// folder.
const PublicationsDir = "publications"

// maxPublicationFile bounds one publication's file as it is read.
const maxPublicationFile = 16 << 10

// Publication is one publication's record: the public repository it went to,
// by its key (vcs.RepoKey of the charter's [mirror] remote), the private merge
// it published, the public commit that holds the merge's tree or a later
// merge's that covers it, the merge's public line, which that commit says but
// for a covered merge, and its kind, one of PublicKinds, the publishing App's
// bot that wrote it, and when. Remote is required of every record, written
// (WritePublication) or read (ValidatePublicationJSON). Kind is
// required of a record written now (WritePublication); a record with no kind
// is read only where it names its remote, which none written before the kind
// was kept does.
type Publication struct {
	SchemaVersion int       `json:"schema_version"`
	Remote        string    `json:"remote"`
	Merge         string    `json:"merge"`
	Public        string    `json:"public"`
	Line          string    `json:"line"`
	Kind          string    `json:"kind,omitempty"`
	Bot           string    `json:"bot"`
	At            time.Time `json:"at"`
}

// Publications is the folder of the publications.
func (s Store) Publications() string { return filepath.Join(s.Dir, PublicationsDir) }

// PublicationPath is the record of the publication of merge to the public
// repository whose key is remote: publications/<host>/<owner>/<name>/<merge>.json,
// so that a merge's records of two public repositories are two files. The
// schema holds both parts to forms that name a file under the folder alone.
func (s Store) PublicationPath(remote, merge string) string {
	return filepath.Join(s.Publications(), filepath.FromSlash(remote), merge+".json")
}

// ValidatePublicationJSON checks a publication's bytes against their version's
// schema, as a pause's are read, and refuses one with no remote. The schema
// cannot require the remote, which was added to its version in place, so the
// read holds it here: a record that names no public repository would be one
// that no publication goes by, and its merge would be published again. Only
// a binary from before the remote, or a person, writes one, so the refusal
// says how to bring the record up and keep it so.
func ValidatePublicationJSON(raw []byte) (*Publication, error) {
	raw, err := readAt(kindPublication, raw, nil)
	if err != nil {
		return nil, err
	}
	var p Publication
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	if p.Remote == "" {
		return nil, fmt.Errorf("the publication of %q names no public repository, which every publication holds as its remote, by its key, <host>/<owner>/<name>: it was written by an older saasy or by hand. Install this saasy on every machine that publishes, then give the record the remote of the public repository it went to and move its file to the path its fields name, publications/<remote>/<merge>.json, or remove it where the records hold a record of that merge to that repository already", p.Merge)
	}
	return &p, nil
}

// ReadPublications reads every publication of the project, to every public
// repository, in the order of their files' paths. A file under the folder
// that is not a publication, cannot be read, or is not named for the public
// repository and the merge it names refuses the read whole, and so does a
// folder under it that cannot be read: a record that cannot be read could be
// the last one, and a publication that went by it would not know where the
// public side stands.
func (s Store) ReadPublications() ([]*Publication, error) {
	if info, err := os.Lstat(s.Publications()); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil || !info.IsDir() {
		return nil, fmt.Errorf("the publications of the records, %s, are not a folder: %v", s.Publications(), err)
	}
	// No link is followed: one to a folder is not walked into, and one named
	// as a record is refused at its read.
	var paths []string
	err := filepath.WalkDir(s.Publications(), func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(d.Name(), ".json") {
			paths = append(paths, path)
		}
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("reading the publications of the records, %s: %w", s.Publications(), err)
	}
	var out []*Publication
	for _, path := range paths {
		raw, err := safefs.Read(path, maxPublicationFile)
		if err != nil {
			return nil, fmt.Errorf("reading the publication %s: %w", s.Rel(path), err)
		}
		p, err := ValidatePublicationJSON(raw)
		if err != nil {
			return nil, fmt.Errorf("the publication %s: %w", s.Rel(path), err)
		}
		if named := s.PublicationPath(p.Remote, p.Merge); path != named {
			return nil, fmt.Errorf("the publication %s names the merge %s published to %s, and its file is not named for them, as %s is", s.Rel(path), p.Merge, p.Remote, s.Rel(named))
		}
		out = append(out, p)
	}
	return out, nil
}

// encodePublication is p's bytes, checked against its version's schema, and
// the path of its file. Its schema holds the remote to a repository's key and
// both commits to an ID's form, so the path names a file under the folder
// and no other.
func (s Store) encodePublication(p *Publication) (raw []byte, path string, err error) {
	if raw, err = Encode(p); err != nil {
		return nil, "", err
	}
	if _, err := ValidatePublicationJSON(raw); err != nil {
		return nil, "", fmt.Errorf("refusing to write the publication of %q: %w", p.Merge, err)
	}
	return raw, s.PublicationPath(p.Remote, p.Merge), nil
}

// writePublication writes p's file, checked against its version's schema,
// and returns its path.
func (s Store) writePublication(p *Publication) (string, error) {
	raw, path, err := s.encodePublication(p)
	if err != nil {
		return "", err
	}
	return path, writeAtomic(path, raw)
}

// WritePublication records a publication: its file written as this binary's
// version, committed, and pushed, under the records lock as every write, a
// push that fails a warning (WritePublications, of one).
func (s *Service) WritePublication(ctx context.Context, p *Publication) error {
	return s.WritePublications(ctx, []*Publication{p})
}

// writePublicationFile and removePublicationFile are a publications' write's
// file operations (WritePublications); tests replace them to fail one part
// way.
var (
	writePublicationFile  = writeAtomic
	removePublicationFile = os.Remove
)

// WritePublications records the publications of one public commit, of the
// merge whose tree it holds and of each merge it covers, in one commit,
// under the records lock as every write, a push that fails a warning. Their
// files are written in the order given, the merge whose tree was published
// first, so that a write stopped between two never leaves a covered merge
// the newest recorded without it. One that fails part way, or whose commit
// fails, takes out what it wrote newest first, the first file last and only
// once every other is out: a removal that fails is passed over and the rest
// go on, the first file kept beside what is left, so that no older merge
// stands as the newest recorded, and the error names every file left. A
// merge recorded already for its public repository is refused: one merge is
// published once to each. So is one with no kind, which every
// record written now holds, the import writing back one without a kind only
// where it names its remote, and one with no remote, which every record
// holds. Each is checked against the schema before its path is made of it,
// and before any file is written.
func (s *Service) WritePublications(ctx context.Context, pubs []*Publication) error {
	if len(pubs) == 0 {
		return nil
	}
	release, err := s.lock(ctx)
	if err != nil {
		return err
	}
	defer release()
	raws, paths := make([][]byte, len(pubs)), make([]string, len(pubs))
	for i, p := range pubs {
		p.SchemaVersion = SchemaVersion
		switch {
		case p.Kind == "":
			return fmt.Errorf("refusing to write the publication of %q with no kind: a publication records its line's kind, one of %s", p.Merge, strings.Join(PublicKinds, ", "))
		case p.Remote == "":
			return fmt.Errorf("refusing to write the publication of %q with no remote: a publication records the public repository it went to, by its key, <host>/<owner>/<name>", p.Merge)
		}
		if raws[i], paths[i], err = s.Store.encodePublication(p); err != nil {
			return err
		}
	}
	var written, rels []string
	undo := func() error {
		var left []error
		for i, path := range slices.Backward(written) {
			if i == 0 && len(left) > 0 {
				left = append(left, fmt.Errorf("%s is left, so that no merge it covers stands as the newest recorded without it", s.Store.Rel(path)))
				break
			}
			if err := removePublicationFile(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
				left = append(left, fmt.Errorf("%s is left: %w", s.Store.Rel(path), err))
			}
		}
		return errors.Join(left...)
	}
	const undone = "the publications are not recorded"
	for i, path := range paths {
		if _, err := os.Lstat(path); err == nil {
			return s.putBack(fmt.Errorf("the records hold a publication of the merge %s to %s already", pubs[i].Merge, pubs[i].Remote), "the publications' records", undone, undo)
		}
		if err := writePublicationFile(path, raws[i]); err != nil {
			return s.putBack(err, "the publications' records", undone, undo)
		}
		written, rels = append(written, path), append(rels, s.Store.Rel(path))
	}
	p := pubs[0]
	msg := fmt.Sprintf("publication: %s as %s on %s", p.Merge[:10], p.Public[:10], p.Remote)
	if len(pubs) > 1 {
		msg += fmt.Sprintf(", covering %d merge(s) before it", len(pubs)-1)
	}
	return s.commitOrUndo(ctx, msg, strings.Join(rels, ", "), undone, undo, written...)
}
