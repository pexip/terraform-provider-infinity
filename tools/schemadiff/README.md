# schemadiff

`schemadiff` compares the provider's resource schemas against the Infinity API configuration schemas shipped in [`go-infinity-sdk`](https://github.com/pexip/go-infinity-sdk). It lists the provider changes needed to match the latest API version.

Use it to:

- find gaps between provider resources and the API (missing attributes, wrong types, defaults, validators)
- plan an upgrade to a new Infinity version, with one change list per resource and one PR per resource

## How it works

The tool loads three things:

1. **The provider schemas.** It creates every resource registered in the provider and reads its Terraform schema, including defaults and the `OneOf`, `LengthAtMost` and `Between` validators.
2. **The latest API schema.** By default, this is the highest `config-vNN` (or `configuration-vNN`) directory in `../go-infinity-sdk/schema`.
3. **The baseline API schema.** By default, this is the schema for the SDK major version in `go.mod`. For example, `go-infinity-sdk/v42` uses `config-v42`.

The tool compares each provider resource with the latest schema. It then runs the same comparison against the baseline and tags each finding:

- **`new in vNN`**: the finding appears only in the latest version, or its details changed since the baseline. These are the changes the upgrade needs.
- **`pre-existing`**: the gap also exists against the baseline.

## Prerequisites

- Run the tool from the **repository root**. It reads `./go.mod` and looks in `./testdata`, `./templates` and other provider paths.
- Check out `go-infinity-sdk` next to this repository (`../go-infinity-sdk`), or point to it with `-sdk-dir` and `-schema-dir`.
- The SDK checkout must contain the schema for the version you're comparing against. To add a new version, run `schema/download-schema.sh` in the SDK against a Manager running that version. The script writes one JSON file per resource to a directory, for example `config-v44/`.

## Quick start

Run the tool from the repository root with `go run`:

```sh
go run ./tools/schemadiff [flags]
```

```sh
# Report of what changed in the latest schema, as markdown
go run ./tools/schemadiff

# Also list gaps that already exist against the baseline
go run ./tools/schemadiff -show-pre-existing

# Report for one resource
go run ./tools/schemadiff -resource conference

# Report written to dist/schema-diff/report.md instead of the terminal
go run ./tools/schemadiff -out-dir dist/schema-diff

# Upgrade plan: one markdown file per resource, written to dist/schema-upgrade
go run ./tools/schemadiff -mode upgrade -out-dir dist/schema-upgrade

# Upgrade plan that also includes pre-existing gaps
go run ./tools/schemadiff -mode upgrade -scope all -out-dir dist/schema-upgrade
```

## Modes

### `report` (default)

Lists the differences between the provider and the latest schema, grouped by resource, including validator checks. By default it shows only findings tagged `new in vNN`. Pre-existing findings are hidden, and the summary line says how many. Add `-show-pre-existing` to list every difference. The output has these sections:

- **Upgrade PRs:** a table of the PRs that `upgrade` mode would plan with the same `-scope`: one row per resource to update or create, with the number of changes and any SDK work needed first (`Add fields: ...` or `Add SDK model`).
- **Unmapped resources:** API schemas with no provider resource (`no provider resource`), and provider resources with no API schema (`no API schema`).
- **One table per resource:** each row is a field, the issue, details, and the tag. If a finding changed since the baseline, the tag also shows the old value (`was: ...`).
- **API field changes:** fields that exist in both versions but whose definition changed. Changes to `help_text` may mean the docs need updating.

The report goes to the terminal. With `-out-dir`, the tool writes it to `report.md` in that directory instead, or to `report.json` with `-format json`.

### `upgrade`

Turns the report into a change list for each resource, sized for one PR. Each resource section includes:

- the API schema file and the SDK model file (`../go-infinity-sdk/config/<name>_model.go`)
- **SDK model missing fields:** fields being added or changed that the SDK model doesn't declare yet. Add these to the SDK first.
- the provider files to touch: the resource, unit and integration tests, `testdata` min/full folders, the docs template, examples, and generated docs. Missing files are marked `(does not exist)`.
- a numbered table of actions (`Add attribute`, `Change attribute type`, `Update default`, `Update OneOf validator`, `Deprecate attribute`, and so on)
- the raw API definition of each changed field, from the latest version and the baseline

Upgrade output also lists **new resources to create**: API schemas with no provider resource, with their fields and SDK model (if there is one).

`-scope` controls what an upgrade plan includes. It also sets which PRs the report's Upgrade PRs table lists:

- `new` (default): only changes introduced in the latest version
- `all`: also pre-existing gaps. Pre-existing validator-only findings (max length, range, sensitive) are still left out.

In both scopes, the plan leaves out findings where the provider has no validator at all, because adding validators isn't part of an upgrade. It also skips missing attributes for fields the API has deprecated.

With `-out-dir`, the tool writes `index.md` (a summary table linking to each resource) and one `<resource>.md` file per resource. Each file has the steps for applying the changes, so you can hand a single file to whoever makes that PR.

## Flags

| Flag | Default | Description |
|---|---|---|
| `-mode` | `report` | `report` or `upgrade` |
| `-resource` | | Only compare this resource. Use the provider name without the `infinity_` prefix, for example `conference`. |
| `-format` | `markdown` | `markdown` or `json`. In upgrade mode, ignored when `-out-dir` is set. |
| `-latest` | highest version found | Name of the latest schema directory, for example `config-v43` |
| `-baseline` | SDK version in `go.mod` | Name of the baseline schema directory, for example `config-v42` |
| `-schema-dir` | `../go-infinity-sdk/schema` | Directory containing the `config-vNN` schema directories |
| `-sdk-dir` | `../go-infinity-sdk` | SDK checkout, used to find SDK models in upgrade mode |
| `-scope` | `new` | `new` or `all`. Sets what the upgrade plan includes, and which PRs the report's Upgrade PRs table lists. |
| `-out-dir` | | Write the output to files in this directory instead of the terminal. Report mode writes `report.md` (or `report.json`). Upgrade mode writes `index.md` and one file per resource. |
| `-show-pre-existing` | `false` | Report mode only: also list findings tagged `pre-existing` |
| `-include-readonly` | `false` | Also report read-only API fields that are missing from the provider |
| `-fail-on-findings` | `false` | Exit with a non-zero status if anything is reported. Useful in CI. Pre-existing findings only count with `-show-pre-existing`. |

## Issue types

| Issue | Meaning |
|---|---|
| `missing attribute` | The API field has no provider attribute. |
| `extra attribute` | The provider attribute isn't in the API schema. It may have been removed or renamed. |
| `type mismatch` | The provider attribute type doesn't match the API field type. |
| `required mismatch` | The API and provider disagree on whether the field is required. |
| `read-only in API` | The API field is read-only, but the provider attribute can be configured. |
| `default mismatch` | The provider default differs from the API default. |
| `choices mismatch` | The `OneOf` validator differs from the API's `valid_choices`, or is missing. |
| `max length mismatch` | The `LengthAtMost` validator differs from the maximum in the API help text, or is missing. |
| `range mismatch` | The `Between` validator differs from the range in the API help text, or is missing. |
| `deprecated in API` | The API marks the field as deprecated. |
| `not sensitive` | The field name suggests a secret, but the attribute isn't marked `Sensitive`. |
| `no provider resource` | The API schema has no provider resource. |
| `no API schema` | The provider resource has no API schema. |

A field counts as required when the API rejects a create request without it: it isn't blank, nullable or read-only, and it has no default, or its default is empty (`""` or `null`). An empty default on a field that can't be blank still fails validation, so it doesn't make the field optional. Timestamp and UUID defaults are generated when the schema is downloaded, so they aren't compared as fixed defaults.

## Handling intentional differences

When the provider and API differ on purpose, add the difference to `overrides.go` so it stops being reported:

- `schemaNameOverrides`: the provider resource name differs from the schema file name, for example `global_configuration` uses `global.json`.
- `skippedResources`: provider resources with no API, for example password hash resources that are computed locally.
- `ignoredAPIFields` / `ignoredTFAttrs`: fields never expected on the other side, such as `id` and `resource_uri`.
- `ignoredFields`: fields to ignore for one resource, each with a reason.

## Typical upgrade workflow

1. Download the new version's schema into the SDK, for example `schema/config-v44/`.
2. Run `go run ./tools/schemadiff -mode upgrade -out-dir dist/schema-upgrade` to generate a plan for each resource in `dist/schema-upgrade`.
3. For each resource file, in one PR per resource:
   1. Add any **SDK model missing fields** to the SDK model and its create/update request structs. Then bump the SDK in this repo.
   2. Update the resource schema, model struct and create/read/update mappings.
   3. Update the unit test, integration test, and `testdata` min/full configs, following the test pattern in `.claude/CLAUDE.md`.
   4. Update templates and examples, then regenerate docs with `tfplugindocs generate --provider-name infinity`.
   5. Run `go test -tags unit ./internal/provider/ -run <ResourceTest>` and `golangci-lint run`.
4. Once the provider depends on the new SDK major version, the baseline moves forward with it. Rerun `go run ./tools/schemadiff` to confirm nothing tagged `new in vNN` is left.

## Tests

```sh
go test -tags unit ./tools/schemadiff/
```
