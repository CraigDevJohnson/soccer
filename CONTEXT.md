# Let's Plan Soccer

The Boise historical archive preserves observations from the league and the evidence that supports them.

## Language

**Verified evidence** is a snapshot's saved file at its expected location under `evidence/`, whose bytes match the snapshot's recorded SHA-256 and whose contents decode to a JSON object. Publication additionally checks which fields the archive may retain for that kind of source.

**Failed verification** means a reader attempted to verify the evidence and a required check failed. The reason identifies the failed check, such as a missing file or a checksum mismatch.

**Unchecked by the explorer** means the explorer skipped a snapshot's evidence because the file exceeded its read limit. The file's integrity remains undetermined by the explorer, and independently stored records remain available.
