What go-dst-kit v0.4.0 wrote, kept so later releases prove they still read it
(site/reference/compatibility.md). Generated from main at e6b291d4 (the
v0.4.0 candidate, kit "(devel)"), by running cmd/dst's TestFixtureCounter with
DST_FIXTURE=1 -dst.seeds=1 -dst.json=seeds.jsonl -dst.bundle=DIR -dst.save.
Only paths were edited (the build machine's home and Go root, and the
bundle path in seeds.jsonl). Never regenerate it: a release adds its own
directory next to this one.

- bundle/: the failure bundle (dst-bundle/2.1)
- seeds.jsonl: the -dst.json records (schema 2)
- corpus/dst/: the corpus entry (version 2)
- expect.json: what the run was (fingerprint, steps, failure, format
  versions), written when the fixture is generated; the tests read it per
  directory and hard-code none of it. A release writes its own.
