---
status: intact
layer: framework
keeps-guarantee: yes
---

# How the take merges two versions of a ticket, and the virtual base it compares them against

*Status: intact.*

**Decision:**

1. The check before the take's merge judges what the merge will make of a ticket. Where `main`'s version of a ticket the tip touched equals the merge base's, git takes the tip's whole, and the tip's version is judged against `main`'s; where `main` changed it since the base, the merge replays the session's changes onto `main`'s version, so the check judges that replay, and a field both sides changed apart refuses the take before the merge. A run file the tip holds as `main` or any merge base holds it is no change of the session's. The check after the merge, of the result against `main`, stays as strict as it was.
2. The replay is given every real merge base's version of the ticket (`git merge-base --all`, each base's blob, nil where a base lacks it), and a comment any real base holds is never the session's new one.
3. The clear a person's move to `ready` makes is carried: where the session's version is `ready` with those fields cleared, no real base's version is so, and the merged status is `ready`, the merge clears them too (`clearedOnReady`).
4. A kept conflict follows the folder: when the folder's version of a ticket the clone holds in conflict moves before the resolve, the session's pull replays `conflicts/<id>` onto the new version against the clone's `tickets/<id>` as it was before the pull, the session's fields carried, the conflicting ones among them; `tickets/<id>` becomes the new version with the session's comments carried; and the pull warns again. A replay that is no valid ticket is kept the same way round.
5. An author, a new comment's or a new ticket's, is judged with its case folded and its spaces, format characters, Unicode's default-ignorable code points, and variation selectors taken out; letters of another script that look alike stay display-only. `resolve --keep local` proceeds when the other version cannot be read, saying so.
6. With several merge bases the replay compares each side against one version made of the bases as git makes its virtual base, a field at a time (`foldBases`): where the bases hold a field alike, that value; where two hold it apart, the value of the one that differs from their own merge base's (`git merge-base --all` of the two, read by ID); more than two folded as git folds them, from the oldest by commit date, each next one against the merge base of it and those folded before, and a pair whose own merge bases are several folded the same way first; the order can only matter where a field is left with no value, as below. A ticket one base lacks and their merge base lacks too is the other base's.
7. Where two bases hold a field apart from each other and from their own merge base's, or one lacks the ticket their merge base holds, or the commits read for one path pass sixteen (`maxFoldCommits`), the virtual base has no value for that field (for every field in the last two cases), and both sides' values count as changed, so they are a conflict unless they agree, kept in the clone at the session's pull and refusing the take with the field kind's way out.
8. With two bases and one merge base of their own, the check before the merge builds the virtual base's entry of a ticket as git does (`takeJudge.gitsBase`) and judges each changed path once: where `main`'s entry equals it, the tip's version is judged against `main`'s, strictly; where the tip's equals it, nothing is judged; else the replay is. Deeper histories keep the rule of judging against each base, the result check the backstop, and so does a ticket path any of those commits holds as anything but a `100644` file (`takeJudge.plainAt`); a base holding a link or a folder there counts as a ticket with no values.

**Why:**

- Judging the tip's version strictly everywhere refused the ordinary race the replay was made to merge: a session's comment or update on a ticket the daemon had commented on, retried, or marked in the minute before the take.
- With several merge bases, git's stage 1 for a file both bases changed is the bases' own common ancestor, older than either, so a write that set a field back to the value one base holds read as no change and was dropped, with no conflict and no warning.
- In every criss-cross the records make, the two bases are a session commit and a daemon commit a take merged cleanly, so the virtual base is exact there; where the bases changed a field apart, git's choice of the ancestor's value would lose a write, and a conflict is the safe answer.
- A comment once written never changes, so the set of comments the real bases hold is exact.
- Letters of another script that look alike stay display-only because every reader that acts on an author matches it exactly and needs a run no new comment may carry.
- git merges a file's mode apart from its content, while the check compares an entry's mode and object together.
- The check before the merge takes the merge's own read, so that it judges the tip whole exactly where git takes it whole.

**Rejected:**

- Several merge bases treated as none, every field the sides hold apart a conflict: a false conflict in every criss-cross.
- Every real base read as a base of its own: it loses a write.
- The ancestor's value where the bases changed a field apart, as git's inner merge takes it.
- The two-base, one-ancestor case built exactly and anything deeper treated as no base: a nested criss-cross makes a false conflict.
- git's `merge-tree` asked for the bases' merge: a top-level merge does not use the inner merge's rule, and it is one more git call on a history a session wrote.
- The session's pull replaced by the take's merge of the same pair where it lands later: it removes the common criss-cross and not the rest, and adds a mechanism for a rare race.
- Leaving the stale mark of a clear the merge did not carry for a person to act on by hand, in place of carrying the clear.
- The session's next command as the way out of the race, in place of judging the replay; judging only the merged result; `resolve --keep remote` refused once the folder moved, the session made to write its values again.
