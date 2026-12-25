---
status: intact
layer: framework
keeps-guarantee: yes
revises: [2026-10-02-rendering-the-builder-protocol]
---

# How a Builder's run is given its rules: apart from its instructions, read once, and joined in one place

*Status: intact.*

**Decision:**

1. **In place of points 1 to 5 of `2026-10-02-rendering-the-builder-protocol`:** the text a run's instructions open with is the Builder's instructions, `instructions/builder.md.tmpl`, which hold no rule. The rules travel beside it in the run's spec, in three texts (`runner.Rules`): the default rules, the project's, and the safety rules. A spec with no Builder's instructions, or with no safety rules, is refused before anything starts.
2. One function joins the parts (`runner.Instructions`), for both runners: the Builder's instructions, the skills' list, the default rules, the project's rules, the repository's own files, the safety rules, the bounds. A second one makes the text (`withRepo`), and the count against `runner.InstructionsMax` is of its answer with none of the repository's files, so a part cannot be in the text and not in the count. What a launch alone knows, the paths its harness writes and the names it closes, the launcher says before the claim by the function its launch uses, so a run that passes the count cannot fail at its launch for its size.
3. The header over the repository's files stays the launcher's text (`rulesHeader`), and says how those files rank beside a rule.
4. The rules are rendered by `charter`, which already renders the Architect's from the same sources (`charter.BuilderRules`), and `runner` takes them as text: it knows no rule and no role.
5. A run reads its rules once, and the count, the record, and the launch are given that value, never a second read.
6. A shadow reads them again from the two commits its real run's record names (`charter.BuilderRulesAt`): the studio's, and of the charter's commit the `[rules]` table alone, decoded without the charter's checks.
7. Only a charter's `off` leaves a default rule out of a run. What its `architect/AGENTS.md` holds is the Architect's workspace's affair (`charter.defaultRulesOf`), and a run never sees that file.

**Why:**

- A charter's own Builder's instructions replace saasy's whole, so a rule written there would be lost with them, and a rule changed later would never reach that project.
- The safety rules stand after the repository's files so that none of those files has the last word on them.
- A sync may move the rules in force while a run is set up. Two reads could then give a session one text and its record the commit of another, and a shadow would be told what its real run was not.
- An older charter may hold what this saasy refuses elsewhere in the file, a template under a name it no longer takes among them. That stopped nothing when the real run read it, so it does not stop its shadow.

**Rejected:**

- The rules' text kept on the record: it would be in every run's record, and the two commits already say it.
- The rules as a field the launchers each place: the two harnesses would come to order them differently.
- A shadow given the rules in force when it starts: a sync between the two runs would make the comparison one of rules as much as of Builders.
