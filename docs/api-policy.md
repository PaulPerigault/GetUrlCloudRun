# API compatibility policy

The contract of `/api/v1` and `/health` is [openapi.json](openapi.json) and the schemas in [schemas/](schemas). A test
replays every documented answer and compares it with them: a new field, or a required field that is
renamed or removed, fails the build unless the schema changes in the same pull request.

## Before v1.0.0

Shapes can still change in a minor version. The changelog says so.

The release notes of v1.0.0 list the frozen routes, fields and statuses. release-please takes them from the body of
the commit that carries `Release-As: 1.0.0`, so that commit must hold the list.

## From v1.0.0

For `/api/v1` and `/health`:

- No field, route, parameter or status is removed or renamed, and none changes type or meaning.
- A field, a route or an optional parameter can be added. A client must ignore the fields it does not know.
- An optional field never becomes required in a request, and a field that is always present in an answer stays present.
- The text of `error` is for people. A client reads the status code, not the text.

## Retire a field or a route

1. Mark it `deprecated` in the description, with what replaces it, and write it in the changelog.
2. Keep it for at least six months and one minor version.
3. Remove it only in `/api/v2`.

## Break the contract

A change that these rules forbid goes to `/api/v2`, next to `/api/v1`. Both answer for at least six months after the
release of `/api/v2`. An ADR says why the break is worth it.
