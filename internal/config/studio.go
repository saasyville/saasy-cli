package config

// The studio's layout: the folders and files of a project's studio that saasy
// reads or names, by their names. The layout is saasy's and the same in every
// project, so its names are fixed and no charter key renames them.
//
// This file holds folder and file names alone: every string's folder parts
// become words TestNoStudioFolderIsSpelledOutsideItsHome (studio_test.go)
// guards elsewhere. Paths, help, and messages take these names from here;
// statuses, field keys, and other words belong with their readers. The test
// documents the syntax it sees and the other uses of each word it allows.
// Tests may spell a name to hold the layout a person sees.
//
// Paths are from the studio's top, joined with slashes, except the names
// explicitly described as relative to their containing folder below.
const (
	// StudioBlueprintsDir is the folder of the project's shared knowledge, the
	// one folder of the studio a Builder's run is handed to read. An Inputs
	// row names a file of the studio by its path under it.
	StudioBlueprintsDir = "blueprints"

	// StudioSpecsDir is relative to StudioBlueprintsDir: a living spec is a
	// Markdown file directly in this folder, and an old spec a file or a
	// folder in it named by its S-number, an S-file or an S-folder.
	StudioSpecsDir = "specs"

	// StudioSpecsIndexFile and StudioRetiredFile are relative to
	// StudioBlueprintsDir, in the specs' folder: the index the sync writes of
	// the living specs, which is no spec, and the list of the codes a split
	// retired, which no spec takes again.
	StudioSpecsIndexFile = StudioSpecsDir + "/" + StudioIndexFile
	StudioRetiredFile    = StudioSpecsDir + "/retired.toml"

	// StudioDecisionsDir holds the decisions. It is a path from the studio's
	// top, under the blueprints folder.
	StudioDecisionsDir = StudioBlueprintsDir + "/decisions"

	// StudioTracksDir and StudioResearchDir are at the studio's top.
	StudioTracksDir   = "tracks"
	StudioResearchDir = "research"

	// StudioTrackFile is relative to each track's folder in StudioTracksDir.
	StudioTrackFile = "track.md"

	// StudioPlanFile, StudioBoardFile, and StudioEndedFile are relative to
	// StudioTracksDir, beside the tracks' folders: the plan, the one hand-kept
	// order of the live tracks; the board, which the sync writes from the plan
	// and the tracks' fields for people to read; and the ended list, the entry
	// each ended track leaves.
	StudioPlanFile  = "plan.toml"
	StudioBoardFile = "plan.md"
	StudioEndedFile = "ended.toml"

	// StudioHandoffFile names the project's handoff at the studio's top
	// and each track's handoff in its folder. Each replaces the last whole.
	StudioHandoffFile = "handoff.md"

	// StudioDomainDir holds the project's domain, its layers and its
	// glossary; StudioGotchasFile the verified facts from outside, and
	// StudioGotchasDir their parts once split, a name of its own so that the
	// file's name can move into the folder. Each is a path from the studio's
	// top, under the blueprints folder, which the Architect's built-in
	// instructions name.
	StudioDomainDir   = StudioBlueprintsDir + "/domain"
	StudioGotchasFile = StudioBlueprintsDir + "/gotchas.md"
	StudioGotchasDir  = StudioBlueprintsDir + "/gotchas"

	// StudioCriteriaDir holds the values people and agents judge work by. It
	// is at the studio's top, since they say how the project works and not
	// what it builds.
	StudioCriteriaDir = "criteria"

	// StudioOldCriteriaDir is where a studio kept its criteria before they had
	// a folder at its top. Nothing in it is read as criteria: the name is here
	// so that a studio with files still there is told to move them.
	StudioOldCriteriaDir = StudioBlueprintsDir + "/criteria"

	// StudioGlossaryFile is the project's glossary, in the domain's folder,
	// which the Architect's built-in instructions send a session to for a word
	// it does not know.
	StudioGlossaryFile = StudioDomainDir + "/glossary.md"

	// StudioHandbookFile is the handbook, one of the domain's layers, and
	// StudioHandbookDir holds its parts instead once it is split. The project's
	// rules once stood there under a heading of their own, and a studio that
	// still has the heading is told to move them to StudioRulesFile.
	StudioHandbookFile = StudioDomainDir + "/layers/handbook.md"
	StudioHandbookDir  = StudioDomainDir + "/layers/handbook"

	// StudioRulesDir is the folder of the project's own rules, at the studio's
	// top. StudioRulesFile holds their words, each item of its lists one rule
	// with its ID, and StudioRuleRolesFile which roles each is written for,
	// a table for each rule. Both are paths from the studio's top.
	StudioRulesDir      = "rules"
	StudioRulesFile     = StudioRulesDir + "/project.md"
	StudioRuleRolesFile = StudioRulesDir + "/roles.toml"

	// StudioIndexFile is the file a folder of the studio opens at: a spec kept
	// as a folder is read from its index. It is relative to that folder.
	StudioIndexFile = "index.md"

	// StudioSkillsDir is the folder of the project's own skills. A skill is
	// filed under its role's folder, named for the role (RoleArchitect,
	// RoleBuilder, RoleInspector), or under SkillsShared. The built-in skills
	// the binary writes for a session are filed the same way (SkillDirs).
	StudioSkillsDir = "skills"

	// SkillsShared is relative to the skills folder, beside the roles'
	// folders, and holds skills every role gets. It also names the built-in
	// skills' folder in the embedded templates, which must be renamed with it.
	SkillsShared = "shared"

	// StudioSubagentsDir is the folder of the project's subagents, beside the
	// skills: one Markdown file per subagent, directly in it, named for the
	// subagent, which saasy installs into the Architect's workspace.
	StudioSubagentsDir = "subagents"

	// StudioResultsDir is the folder of the results kept by hand.
	StudioResultsDir = "results"

	// StudioReviewersDir holds the readers' rows: StudioReadsFile, each
	// reader's read of a pull request, StudioFindingsFile, the findings on
	// it, and StudioChecksFile, each run of the Chief's check of a pull
	// request's round, which the tally reads.
	StudioReviewersDir = StudioResultsDir + "/reviewers"
	StudioReadsFile    = StudioReviewersDir + "/reads.csv"
	StudioFindingsFile = StudioReviewersDir + "/findings.csv"
	StudioChecksFile   = StudioReviewersDir + "/chief-checks.csv"

	// StudioBuildersDir holds the Builders' rows: StudioComparisonsFile, each
	// comparer's call on a shadow beside its lead, which the tally reads, and
	// StudioRunsFile.
	StudioBuildersDir     = StudioResultsDir + "/builders"
	StudioComparisonsFile = StudioBuildersDir + "/comparisons.csv"

	// StudioEvaluationsDir holds each evaluation's record, a Markdown file
	// named by the day its counts were taken, which the tally finds the last
	// evaluation by, reading the names alone.
	StudioEvaluationsDir = StudioResultsDir + "/evaluations"

	// StudioMarksFile holds the marks, which the tally leaves to it: the tier
	// criteria, among the values work is judged by.
	StudioMarksFile = StudioCriteriaDir + "/tiers.md"

	// StudioReaderShadowsFile holds the reader batches the Chief okays, each
	// a [[batch]] table, which the tally counts by reads.csv's batch column.
	StudioReaderShadowsFile = StudioCriteriaDir + "/reader-shadows.toml"

	// StudioWorkflowsDir is the folder of the project's workflows, beside the
	// skills and the subagents.
	StudioWorkflowsDir = "workflows"

	// StudioRunsFile is the Builders' runs' hand-kept rows, which `saasy
	// records import-rows` writes into the run records.
	StudioRunsFile = StudioBuildersDir + "/runs.csv"
)
