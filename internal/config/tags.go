package config

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// saasy's tag list, shaped as the model list is: each word in one group, with
// its aliases, which are written as the word. The language aliases are
// Linguist's (languages.yml) and GitHub's topics' (github/explore), read from
// the files on 2026-10-29; node, which the two give different meanings, is
// left out. A word or an alias stands once in the whole list.

// The tag groups, in the order `saasy tags` prints them.
const (
	TagLanguage = "language"
	TagArea     = "area"
	TagTask     = "task"
)

// TagGroups are the groups in order.
var TagGroups = []string{TagLanguage, TagArea, TagTask}

// TagWord is one word of the list and the aliases written as it.
type TagWord struct {
	Word    string   `json:"word"`
	Aliases []string `json:"aliases"`
}

// MaxTags is the most tags a row carries.
const MaxTags = 10

// tagRe is GitHub's topics' format: lowercase letters, digits, and hyphens,
// at most 50 characters, a letter or digit first.
var tagRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,49}$`)

// ValidTag reports whether s is in the tags' format.
func ValidTag(s string) bool { return tagRe.MatchString(s) }

// tag is a list's entry from one line: the word, then its aliases.
func tag(fields string) TagWord {
	f := strings.Fields(fields)
	return TagWord{Word: f[0], Aliases: append([]string{}, f[1:]...)}
}

// Tags are saasy's list, by group.
var Tags = map[string][]TagWord{
	TagLanguage: {
		tag("typescript ts typescript2"),
		tag("python py py3 python3 python2 python-3 python-2 python27 python-3-6 python-3-5 rusthon"),
		tag("javascript js"),
		tag("java java-8 java8 java11 java-11 jvm jdk openjdk javase java-se"),
		tag("csharp c-sharp csharp-code csharp-library cake cakescript"),
		tag("php inc php1 php-1 php2 php4 php5 php-5 php52 php-52 php53 php-53 php54 php-54 php55 php56 php-56 php6 php-6 php7 php-7 php71 php-71 php72 php-72 php73 php74 php-74 php8 php-8 php81 php-81 php82 php-82 php83 php-83 php84"),
		tag("shell sh shell-script shell-scripts shellscript bash zsh envrc"),
		tag("cpp cplusplus c-plus-plus cpps cpp98 cpp03 cpp11 cpp14 cpp17 cpp20 cpp0x cpp1y cpp1z cpp2a cplusplus-11"),
		tag("hcl terraform opentofu hashicorp-terraform terraform-configurations terraform-module terraform-modules terraform-providers"),
		tag("go golang golang-examples"),
		tag("c c-language c-programming-language c99 c89 c-ansi k-and-r"),
		tag("rust rs rust-lang rustlang rust-language"),
		tag("ruby jruby macruby rake rb rbx"),
		tag("kotlin"),
		tag("swift swift3 swift-3 swift4 swift-4 swift-language"),
		tag("objective-c obj-c objc objectivec"),
		tag("scala"),
		tag("dart dartlang dart-lang"),
		tag("sql"),
		tag("dockerfile containerfile docker-file"),
		tag("html xhtml html5"),
		tag("css css3"),
	},
	TagArea: {
		tag("cli commandline-interface command-line-interface commandline command-line"),
		tag("web www worldwideweb world-wide-web"),
		tag("frontend frontend-developer"),
		tag("backend backend-developer"),
		tag("api api-client api-wrapper api-rest api-gateway api-server"),
		tag("mobile mobile-apps"),
		tag("desktop desktop-computing desktop-applications"),
		tag("database db databases"),
		tag("devops dev-ops"),
		tag("infrastructure-as-code iac"),
		tag("security security-tools security-vulnerability security-audit"),
		tag("machine-learning ml machinelearning machine-learning-algorithms machine-learning-library machine-learning-application machine-learning-models"),
		tag("data-science datasciences data-science-project data-science-algorithm"),
		tag("systems"),
		tag("game-development game-dev gamedev"),
		tag("operating-system os operating-systems operating-systems-tutorials operating-system-examples"),
		tag("networking"),
	},
	TagTask: {
		tag("bug-fix fix bugfix bug"),
		tag("feature feat new-feature feature-request story"),
		tag("refactor refactoring"),
		tag("perf performance optimization optimize"),
		tag("test tests testing"),
		tag("docs documentation doc"),
		tag("build deps dependencies"),
		tag("ci continuous-integration"),
		tag("chore maintenance"),
		tag("style format formatting"),
		tag("revert"),
	},
}

// ProjectTags are a project's own words, by group: charter.toml's [tags].
type ProjectTags struct {
	Language []string `toml:"language,omitempty" json:"language,omitempty"`
	Area     []string `toml:"area,omitempty" json:"area,omitempty"`
	Task     []string `toml:"task,omitempty" json:"task,omitempty"`
}

// Groups are the project's words by group name.
func (p ProjectTags) Groups() map[string][]string {
	return map[string][]string{TagLanguage: p.Language, TagArea: p.Area, TagTask: p.Task}
}

// SaasysTag is the word of saasy's list that s is, or is an alias of, and
// its group; ok is false for neither.
func SaasysTag(s string) (word, group string, ok bool) {
	for _, g := range TagGroups {
		for _, t := range Tags[g] {
			if s == t.Word || slices.Contains(t.Aliases, s) {
				return t.Word, g, true
			}
		}
	}
	return "", "", false
}

// Check holds a project's own words to the format, each once and none
// already saasy's, word or alias.
func (p ProjectTags) Check() error {
	seen := map[string]bool{}
	for _, g := range TagGroups {
		for _, w := range p.Groups()[g] {
			switch word, group, ok := SaasysTag(w); {
			case !ValidTag(w):
				return fmt.Errorf("[tags] %s: %q is not a tag: lowercase letters, digits, and hyphens, at most 50 characters, a letter or digit first", g, w)
			case ok && word == w:
				return fmt.Errorf("[tags] %s: %q is saasy's own, in its %s group; a project declares only words saasy's list does not hold (`saasy tags` prints it)", g, w, group)
			case ok:
				return fmt.Errorf("[tags] %s: %q is saasy's own, an alias of %s in its %s group; a project declares only words saasy's list does not hold", g, w, word, group)
			case seen[w]:
				return fmt.Errorf("[tags] declares %q twice", w)
			}
			seen[w] = true
		}
	}
	return nil
}

// Canonical are tags as they are written on a row: each saasy's word, an
// alias written as its word, or the project's own, each once, at most
// MaxTags; any other refused, naming the nearest listed word.
func (p ProjectTags) Canonical(tags []string) ([]string, error) {
	if len(tags) > MaxTags {
		return nil, fmt.Errorf("tags names %d tags, and a row carries at most %d", len(tags), MaxTags)
	}
	var own, every []string
	for _, words := range p.Groups() {
		own = append(own, words...)
	}
	every = append(every, own...)
	for _, g := range TagGroups {
		for _, t := range Tags[g] {
			every = append(every, t.Word)
			every = append(every, t.Aliases...)
		}
	}
	out := make([]string, 0, len(tags))
	for _, s := range tags {
		word, _, ok := SaasysTag(s)
		switch {
		case !ValidTag(s):
			return nil, fmt.Errorf("tag %q is not a tag: lowercase letters, digits, and hyphens, at most 50 characters, a letter or digit first", s)
		case !ok && !slices.Contains(own, s):
			near := Nearest(s, every)
			if w, _, saasys := SaasysTag(near); saasys {
				near = w
			}
			return nil, fmt.Errorf("tag %q is neither saasy's (`saasy tags` lists them) nor the project's own ([tags] in charter.toml); the nearest listed is %q", s, near)
		case !ok:
			word = s
		}
		if slices.Contains(out, word) {
			return nil, fmt.Errorf("tags names %s twice, as %q", word, s)
		}
		out = append(out, word)
	}
	return out, nil
}
