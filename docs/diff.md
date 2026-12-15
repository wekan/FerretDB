---
sidebar_position: 11
slug: /diff/ # referenced in README.md
---

# Known differences

<!--
   Each numbered point should have a corresponding, numbered test file https://github.com/FerretDB/FerretDB/tree/main-v1/integration/diff_*_test.go
   Bullet subpoints should be in the same file as the parent point.
-->

1. FerretDB uses the same protocol error names and codes, but the exact error messages may be different in some cases.
2. FerretDB does not support NUL (`\0`) characters in strings.
3. FerretDB accepts nested arrays in numeric GeoJSON MultiPoint coordinates. Other stored nested arrays remain unsupported.
4. Older FerretDB releases converted negative zero to positive zero. New writes
   preserve the sign and nonstandard NaN payloads. Existing values retain the
   representation available in storage. Releases that predate this change cannot
   read SJSON records with the new double metadata.
5. Document restrictions:
   - document fields of double type must not contain `Infinity` or `-Infinity`
     values;
   - document keys must not contain `.` sign;
   - document keys must not start with `$` sign;
6. When insert command is called, insert documents must not have duplicate keys.
7. Update command restrictions:
   - update operations producing `Infinity` or `-Infinity` are not supported.
8. Database and collection names restrictions:
   - name cannot start with the reserved prefix `_ferretdb_`;
   - database name must not include non-latin letters;
   - collection name must be valid UTF-8 characters;
9. FerretDB offers the same validation rules for the `scale` parameter in both the `collStats` and `dbStats` commands.
   If an invalid `scale` value is provided in the `dbStats` command, the same error codes will be triggered as with the `collStats` command.

If you encounter some other difference in behavior,
please [join our community](/#community) to report a problem.
