# Contributing to starling-mcp

Thanks for wanting to help! starling-mcp is an unofficial, read-only community project, and every kind of contribution is welcome: bug reports, notes on how the Starling API behaves, documentation fixes, new tools and code review.

By taking part you agree to follow the [code of conduct](CODE_OF_CONDUCT.md).

- [Ways to contribute](#ways-to-contribute)
- [Development setup](#development-setup)
- [Making a change](#making-a-change)
- [Pull request guidelines](#pull-request-guidelines)
- [Commit messages](#commit-messages)
- [Adding or changing tools](#adding-or-changing-tools)
- [Releases](#releases)
- [Getting help](#getting-help)

## Ways to contribute

- **Report a bug.** Use the [bug report form](https://github.com/mattoddie/starling-mcp/issues/new?template=bug_report.yml). Include the starling-mcp version, the tool involved and the exact error, and strip out your access token, account number, sort code, IBAN, account and transaction IDs, names, address and any other private details.
- **Share what you've learned about the Starling API.** It has quirks, such as fields that are missing for some transaction types or accounts. A note in an issue or [discussion](https://github.com/mattoddie/starling-mcp/discussions) saying *"this field is empty for card payments abroad"* is genuinely useful.
- **Suggest a feature.** Open a [feature request](https://github.com/mattoddie/starling-mcp/issues/new?template=feature_request.yml). If you know the API endpoint involved, from [Starling's API documentation](https://developer.starlingbank.com/docs), include it. It's often most of the work.
- **Improve the docs.** Typos, unclear steps and missing examples are all fair game. Small docs fixes can go straight to a pull request.
- **Write code.** Look for issues labelled [`good first issue`](https://github.com/mattoddie/starling-mcp/labels/good%20first%20issue) or [`help wanted`](https://github.com/mattoddie/starling-mcp/labels/help%20wanted). For anything big, please open an issue first so we can agree on the approach before you invest time.
- **Report a vulnerability privately.** See [SECURITY.md](SECURITY.md). Please don't open a public issue for it.

## Development setup

You need **Go 1.26+** and, to build the image, **Docker**.

```sh
git clone https://github.com/<you>/starling-mcp.git   # your fork
cd starling-mcp
make test
```

`make test` runs the whole suite against a built-in mock of the Starling API in a few seconds. You don't need a Starling account or access token to contribute.

See [docs/development.md](docs/development.md) for the architecture, the mock and a walkthrough of adding a tool.

## Making a change

1. **Fork** the repository and create a branch from `main`, for example `git checkout -b feat/standing-order-tool`.
2. **Make your change** with tests. Keep it focused: one feature or fix per pull request.
3. **Run the checks** that CI runs:

   ```sh
   make test         # go test ./...
   make lint         # gofmt and go vet
   make docs-check   # docs/tools.md matches the code
   make image        # optional: the image builds and the tests pass inside it
   ```

4. **Update the docs.** If you changed tools, run `make docs`. Update `README.md` or `docs/` if behaviour changed, and add a line under **Unreleased** in [CHANGELOG.md](CHANGELOG.md) for anything users will notice.
5. **Open a pull request** against `main` with a [Conventional Commits](#commit-messages) title, and fill in the template.

## Pull request guidelines

- CI must be green. It runs the tests, lint and the generated-docs check, builds the image for amd64 and arm64, and smoke-tests the container.
- Match the existing style: `gofmt`, small focused functions, errors that tell the user what to do, and comments that explain *why* rather than *what*.
- **No new dependencies without discussion.** The project deliberately stays small. The only direct dependencies are the MCP Go SDK and `jsonschema-go`.
- Never include a real access token, account number, sort code, IBAN, account or transaction ID, name, address or real transaction data in code, tests, fixtures or screenshots. Use obviously fake values like `00-00-00`, `12345678` and `1 Example Street`.
- Maintainers may push small fixes to your branch or squash commits when merging.
- Label suggestions (`bug`, `enhancement`, `new-tool`, `documentation`, `breaking`, …) are welcome. Labels sort the auto-generated release notes.

## Commit messages

Commits and pull request titles follow [Conventional Commits](https://www.conventionalcommits.org/en/v1.0.0/). Pull requests are squash-merged, so the PR title becomes the commit on `main`, and a check fails the pull request if its title doesn't match.

- **Format:** `<type>(<optional scope>)<optional !>: <description>`, for example `feat: add standing order tool`, `fix(transactions): keep pending items in the summary`, `docs: explain the TLS choice` or `build(deps): bump golang from 1.27 to 1.28`.
- **Types:** `feat`, `fix`, `docs`, `refactor`, `perf`, `test`, `build` (dependencies, Dockerfile and toolchain), `ci` (workflows), `chore` (anything else, such as `chore(release): v1.2.0`), `revert` and `style`.
- **Description:** imperative mood, lower-case first word and no trailing full stop. Keep the whole subject to 72 characters or fewer.
- **Breaking changes:** add `!` after the type or scope **and** a `BREAKING CHANGE: …` footer in the body or PR description, and label the pull request `breaking`.
- **Body:** explain **why** when it isn't obvious, and reference issues with `Fixes #123`.

## Adding or changing tools

The full guide is in [docs/development.md](docs/development.md#adding-a-tool). The short version:

- Put the tool in the right toolset file under `internal/tools/`, using `add[In]()` with a `Def` and an input struct whose `json` and `jsonschema` tags define the arguments.
- Every tool is `Gate: Read`. starling-mcp never moves money or changes anything: the API client exposes only `Get`, and **a tool that calls a non-GET endpoint will not be accepted. Reviewers check this carefully.**
- Show money as a decimal string with its currency (`£1,234.56`), never add across currencies, and use UK time for output.
- Mask account numbers, IBANs and addresses unless `STARLING_SHOW_IDENTIFIERS=true`.
- Return compact summaries, and never return the access token.
- Write the description for an AI model: what the tool does, side effects, where IDs come from, units, and Starling's own limits.
- Add tests against the mock, then run `make docs`.

Changing an existing tool's name or arguments in an incompatible way, or moving it to a less restrictive gate, is a **breaking change**. Call it out in the PR and the changelog.

## Releases

Releases are made by maintainers by pushing a version tag on `main`. That triggers the workflow that builds and pushes the Docker image, attaches the Claude Desktop bundles to a draft release, publishes the release and, for stable releases, publishes to the MCP Registry. The changelog update for a release goes in a small pull request titled `chore(release): vX.Y.Z`. See [docs/releasing.md](docs/releasing.md).

## Getting help

Ask in [GitHub Discussions](https://github.com/mattoddie/starling-mcp/discussions), or comment on the issue you're working on. No question is too small.
