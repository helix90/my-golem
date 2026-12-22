# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## Project Overview

My-Golem is a comprehensive AIML2 (Artificial Intelligence Markup Language) engine written in Go. It provides both a library for building conversational AI applications and a CLI tool for interactive development. The project implements ~85% of the AIML2 specification with a revolutionary tree-based processing system using Abstract Syntax Trees (AST).

## Development Commands

### Building
```bash
# Build the main binary
make build
# or
go build -o build/golem .

# Build for multiple platforms
make build-all

# Install to GOPATH/bin
make install
```

### Testing
```bash
# Run all tests
make test
# or
go test ./pkg/golem

# Run with verbose output
go test ./pkg/golem -v

# Run under the race detector (wall-clock limits in performance tests are
# skipped here and with -short)
make test-race

# Run specific test categories
go test ./pkg/golem -run TestTreeProcessor
go test ./pkg/golem -run TestThatTag
go test ./pkg/golem -run TestLearning
go test ./pkg/golem -run TestSRAIX

# Run single test
go test ./pkg/golem -run TestTreeProcessor_ProcessTemplate_BasicTags -v

# Test coverage
make test-coverage
# or
go test -v -coverprofile=coverage.out ./...
go tool cover -html=coverage.out -o coverage.html
```

### Code Quality
```bash
# Format code
make fmt
# or
go fmt ./...

# Run linter
make lint
# or
golangci-lint run

# Install dependencies
make deps
# or
go mod tidy && go mod download
```

### Running Examples
```bash
# Run demos from examples-module (its own module; each demo is a
# //go:build ignore file run on its own)
cd examples-module
go run library_usage.go
go run learn_demo.go
go run bot_tag_demo.go
go run list_demo.go

# Telegram bot (requires TELEGRAM_BOT_TOKEN)
export TELEGRAM_BOT_TOKEN="your_token_here"
cd examples-module && go run telegram_bot.go
```

### CLI Usage
```bash
# Interactive mode (maintains state across commands)
./build/golem interactive
golem> load testdata/sample.aiml
golem> chat hello
golem> session create
golem> quit

# Single-command mode (creates new instance per command - state lost)
./build/golem load testdata/sample.aiml
./build/golem chat "hello world"
```

## Architecture Overview

### Critical State Management Pattern

**IMPORTANT**: Golem maintains state (knowledge base, sessions, variables) across operations. Understanding the three usage modes is critical:

1. **Single-Command Mode (CLI)**: Creates new Golem instance per command → state lost between commands
2. **Interactive Mode (CLI)**: Single persistent instance → state preserved across commands
3. **Library Mode**: User controls instance lifecycle → state preserved as long as instance exists

See `ARCHITECTURE.md` for detailed explanation of state persistence patterns.

### Core Components

**Main Engine (`pkg/golem/golem.go`)**:
- `Golem` struct - Central engine with session management and knowledge base
- State-bearing fields: `aimlKB`, `sessions`, `currentID`
- Key methods: `Execute()`, `ProcessInput()`, `CreateSession()`, `SetKnowledgeBase()`, `GetKnowledgeBase()`

**AST-Based Processing Pipeline** (The Revolutionary Feature):
- `ast_parser.go` - Parses AIML templates into Abstract Syntax Trees
- `tree_processor.go` - Processes AST nodes for tag evaluation
- **Eliminates tag-in-tag bugs** by parsing structure before processing
- The only template processor; the old regex-based processors have been removed
- `processor_metrics.go` - Per-operation call counts behind `GetProcessorStats()`
- `aiml_native.go` - Loading, the knowledge base, and helpers the tree processor calls (text, learning, collections)

**Pattern Matching (`graphmaster.go`)**:
- AIML 2.0 graphmaster: each category is a path of words (pattern, then `<that>`, then `<topic>`), matched word by word
- Priority at each word: `$WORD` > `#` > `_` > `WORD` (or `<bot name="..."/>`) > `<set>` > `^` > `*`; the earlier word decides
- Wildcard widths: `*` and `_` match 1+ words, `^` and `#` match 0+ words
- Input is split into sentences, each matched in turn; `<that>` is the last sentence of the bot's previous response
- Captures: `star1...`, `that_star1...` (`<thatstar/>`), `topic_star1...` (`<topicstar/>`)

**Session Management (`session_management.go`)**:
- `ChatSession` struct with isolated state per user
- History tracking: requests, responses, that history
- Variable scopes: session, global, bot properties
- Topic management

**Knowledge Base (`aiml_loader.go`)**:
- `AIMLKnowledgeBase` - Stores patterns and categories
- `Category` - Individual pattern/template pairs
- Pattern indexing for efficient matching
- Support for .aiml, .map, .set, .properties files

**Context Resolution (`context_resolution.go`)**:
- Variable context management
- Wildcard resolution
- That history with indexed access
- Enhanced context with analytics and compression

### Package Organization

- **`/pkg/golem/`** - Main library (19 source files: core engine, AST parser, tree processor, graphmaster, feature implementations; 95 test files)
- **`/cmd/golem/`** - CLI with flag parsing and interactive mode
- **`/examples-module/`** - Library usage, Telegram bot, and tag demos with documentation
- **`/testdata/`** - The bot's AIML, maps and properties, which the Docker image ships (sample.aiml, bot.properties, weather, CalDAV, lists, reminders, persistence); every `<sraix>` service it uses must be configured in its `.properties` (`TestTestDataServicesAreConfigured`), and examples belong in `/examples-module/`
- **`/pkg/golem/testdata/`** - Test fixtures for the loader tests; keep them out of `/testdata/`, since loading a directory merges every file in it (`loader_test/test.properties` would rename the bot)

### Configuration File Formats

**Properties Files (.properties)**:
All `.properties` files must use JSON array format:
```json
[
  ["key1", "value1"],
  ["key2", "value2"]
]
```

**NOT** Java properties format (`key=value`) or flat JSON objects. Keys starting with underscore (e.g., `"_comment"`) are ignored and can be used for documentation.

**Bot Properties** (`bot.properties`):
- Contains bot identity, personality, capabilities, and settings
- Automatically loaded from directories via `LoadPropertiesFromDirectory()`
- Merged into `AIMLKnowledgeBase.Properties`

**SRAIX Configuration** (e.g., `weather-config.properties`, `list-handler-config.properties`):
- Configure external SRAIX services via properties
- Property format: `sraix.servicename.property`
- Available properties: `baseurl`, `urltemplate`, `method`, `timeout`, `responseformat`, `responsepath`, `fallback`, `includewildcards`, `header.<HeaderName>`, `apikey`, `param.<placeholder>`, `default.<placeholder>`, `set.<predicate>`, `username`, `password`, `handler`, `operation`, `reauth`, `body`
- URL template placeholders:
  - `${ENV_VAR}` - Environment variables (e.g., `${PIRATE_WEATHER_API_KEY}`)
  - `{input}` - The SRAIX input text
  - `{apikey}` - API key from headers (Authorization header)
  - `{STAR1}`, `{STAR2}`, ... - Pattern wildcard values
  - `{botid}`, `{host}`, `{hint}` - The tag's attributes
  - `{name}` - A field of JSON or form input, e.g. `{list_id}`, or `{lat}`/`{lon}` from `{"lat":"..","lon":".."}`
  - `{name}` - A predicate the service names with `param.<name>`, e.g. `["sraix.list_get.param.access_token", "list_access_token"]`; the engine passes no session values otherwise
- `default.<placeholder>` gives a placeholder a value when nothing else does; `${ENV_VAR:-fallback}` works in templates, defaults and credentials
- `username`/`password` send basic auth (they can use `${ENV_VAR}`)
- `handler` = `news` with `operation` = `headlines` reads the RSS/Atom feeds in the URL template (comma-separated, e.g. `${NEWS_FEEDS}`) and returns the newest headlines, each feed's in turn; `param.count`, input `all` or a topic; sets `news_status`, `news_headlines`, `news_links`, `news_block`, `news_gap` (`news.go`, `testdata/news*`)
- `handler` = `searx` with `operation` = `answer` (sums and conversions only: a sum is worked out locally by `evalSum` in `searx_sum.go`, a conversion is SearXNG's instant answer; else `searx_status` `skip`/`none`) or `search` (top results) asks a SearXNG instance's JSON API (`searx.go`, `testdata/searx*`)
- `handler` = `wikipedia` with `operation` = `summary`/`page` searches Wikipedia's API (the URL template) and returns the start of the best article, setting `wiki_status`, `wiki_summary`, `wiki_title`, `wiki_url` and `wiki_options` (`wikipedia.go`, `testdata/wikipedia*`)
- `handler` = `caldav` with `operation` = `today`/`upcoming`/`range`/`create`/`get`/`delete`/`move` talks to a CalDAV calendar instead of making one HTTP request (`caldav.go`; see `CALDAV_INTEGRATION.md` and `testdata/caldav-*`)
- `reauth` = an input the bot answers when the service replies 401 Unauthorized (e.g. `LIST RELOGIN`, which logs in again); `<sraix>` then re-reads the service's `param.*` predicates and, if one changed, retries once
- `body` = a request body template with the same placeholders, each value escaped for the Content-Type (URL-encoded for `application/x-www-form-urlencoded`, JSON-string-escaped for JSON, so write `"{name}"` in quotes); prefer it to building a body in AIML, where `&` or `"` in a value breaks it (e.g. `list_login`)
- `set.<predicate>` = JSON path sets a predicate from each successful JSON response, e.g. `geocode` returns `0.lat` and sets `geocode_lon` from `0.lon`
- Reloading properties removes services whose properties are gone
- Values that can come from the user are escaped in URLs (as a path segment before the template's `?`, as a query value after it); header values (e.g. `Bearer {access_token}`) are substituted without escaping
- A placeholder with no value, or an unset `${ENV_VAR}`, fails the request before it is sent
- Request body: none for GET/HEAD/DELETE/OPTIONS; for `application/json` or no Content-Type, JSON input as-is and other input as `{"input": ...}`; for any other Content-Type, the input as-is
- On failure `<sraix>` returns its `default` attribute, then the service's `fallback`, then its content
- `<sraix>` releases the knowledge base read lock (`kbMu`) for the length of its HTTP request (`TreeProcessor.requestSRAIX`); template processing must hold it exactly once
- Automatically configured via `ConfigureFromProperties()` when knowledge base is set
- Example: `export PIRATE_WEATHER_API_KEY="your-key"` then use `${PIRATE_WEATHER_API_KEY}` in URL templates

**Loading Files**:
```go
// Load all files from directory (AIML, maps, sets, properties)
g.LoadAIMLFromDirectory("testdata")

// Properties are automatically loaded and merged
// SRAIX services are automatically configured from properties
```

## Key Implementation Patterns

### Tree Processing System (THE CRITICAL FEATURE)

This is Golem's main innovation. When working with tag processing:

**How It Works**:
1. Template → AST Parser (`ast_parser.go`) → AST (tree of nodes)
2. AST → Tree Processor (`tree_processor.go`) → Evaluated result
3. Each tag type has dedicated processing in `processTag()` and `processSelfClosingTag()`

**Supported Tags**: uppercase, lowercase, formal, capitalize, explode, reverse, acronym, trim, set, get, bot, star, that, topic, srai, sraix, think, condition, random, li, size, version, id (client/session ID), botid (bot's id property, default golem), request, response, map, list, array, set, first, rest, sentence, word, person, person2, gender, learn, unlearn, unlearnf, subj, pred, obj, uniq (see `TREE_PROCESSING_MIGRATION.md` for AST architecture details)

### Tag Evaluation Order

There is no fixed stage order. `processTag()` evaluates a tag's children
first and then the tag itself, so evaluation follows the template's nesting.
The exceptions are `<random>`, `<condition>`, `<learn>` and `<learnf>`, which
choose which children to evaluate, and when:
- `<random>` and `<condition>` evaluate only the `<li>` they pick
- `<learn>`/`<learnf>` evaluate only `<eval>` (and wildcard tags, when the
  teaching category has wildcards) at learn time, keeping every other tag for
  when the learned category is used; tags in a learned `<pattern>` are
  evaluated at learn time, and a bare `<star/>` there becomes `*`

### Testing Strategy

Test naming conventions: `*_test.go` (unit), `*_enhanced_test.go` (advanced), `*_integration_test.go` (integration), `tree_processor_*_test.go` (AST), `*_cache_test.go` (performance)

### Adding New AIML Tags

When implementing a new tag:

1. **Add to AST Parser** (`ast_parser.go`):
   - Update tag recognition in `Parse()`
   - Handle self-closing vs paired tags

2. **Add to Tree Processor** (`tree_processor.go`):
   - Add case in `processTag()` or `processSelfClosingTag()`
   - Implement tag logic with access to `tp.golem` and `tp.ctx`

3. **Add Tests**:
   - Create `tree_processor_<tagname>_test.go` with unit tests
   - Create `tree_processor_<tagname>_integration_test.go` for complex scenarios
   - Add test cases to `testdata/sample.aiml`

4. **Update Documentation**:
   - Update tag list in README.md
   - Update `AIML2_COMPARISON.md` compliance matrix

5. **Child Evaluation**:
   - Children are evaluated before the tag; add the tag to the `skipChildProcessing` list in `processTag()` only if it must choose which children run

### Variable Context Pattern

All tag processing receives `VariableContext`:

```go
type VariableContext struct {
    Session       *ChatSession
    GlobalVars    map[string]string
    BotProperties map[string]string
    Wildcards     map[string]string
}
```

**Access in Tree Processor**:
- `tp.ctx.Session` - Current chat session
- `tp.ctx.Session.Variables` - Session variables
- `tp.ctx.GlobalVars` - Global variables
- `tp.ctx.BotProperties` - Bot properties
- `tp.ctx.Wildcards` - Pattern wildcards

### Learning System

Tags `<learn>`, `<learnf>`, `<unlearn>`, `<unlearnf>` modify the knowledge base in-memory and persist to `learned_categories/` directory. All sessions share the updated knowledge base.

## Debugging

Enable verbose logging:
```go
g := golem.New(true)  // Enable verbose logging
```

Every log line goes through `logredact.go`, which masks secrets: the value of
any secret predicate (`*password*`, `*secret*`, `*token*`, or the user store's
patterns) once it has been set, and inputs matching `DefaultLogRedactions` or
`AddLogRedaction` patterns (the bundled list-credential commands). Log through
`LogInfo`/`LogDebug`/... rather than `g.logger` directly.

Debugging demos are library functions, not programs: `DemoThatContextDebugging()`
(`debugger_demo.go`) and `RunConflictDetectionDemo()` (`conflict_demo.go`).

## Important Files

- `ARCHITECTURE.md` - Critical state management patterns
- `TREE_PROCESSING_MIGRATION.md` - AST architecture details
- `README.md` - User-facing documentation
- `AIML2_COMPARISON.md` - Compliance matrix

## Performance

Caches: text normalization (including input/pattern normalization), variable resolution, and per-tag results for pure text tags (`TemplateTagProcessingCache`). The graphmaster is rebuilt only when categories are added or removed. Reuse Golem instances (don't create per request). Session history default max: 20 items.

## AIML2 Compliance

**Fully Implemented**: Core AIML elements, tree-based processing, pattern matching, wildcards, template processing, variables (all scopes), learning system, data structures (lists/arrays/maps/sets), context awareness (that/topic), external integration (sraix), OOB handling, comprehensive text processing (95% tags), system info tags, RDF operations

**Partially Implemented**: Advanced pattern matching, enhanced context management

**Not Implemented**: System command execution (`<system>`), JavaScript execution (`<javascript>`), Gossip processing (`<gossip>`)

## Recent Changes (from git log)

- Removed the regex-based template processors, the consolidated pipeline, the tree-processing switches, and the unused regex/template/pattern caches; the tree processor handles every tag natively
- `ProcessTemplate*` methods hold the knowledge-base lock; `ChatSession.WithLock` lets callers touch session fields safely
- Wildcards live only in `VariableContext.Wildcards`, not in session variables
- AIML 2.0 graphmaster pattern matching
- Merged Golem v1.6.0: `<learn>` evaluates only `<eval>` at learn time; `<set>` outputs its value
