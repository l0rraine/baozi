# 在 PR 和发布前运行相同的无桌面测试。GUI 包只选不创建窗口的用例。
$ErrorActionPreference = 'Stop'
$packages = @(
  './internal/config', './internal/history', './internal/index', './internal/pinyin',
  './internal/search', './internal/share', './internal/p2p', './internal/builtin',
  './internal/usn', './internal/update', './cmd/baozi-hook', './cmd/baozi-index'
)
go test -count=1 -timeout 240s @packages
if ($LASTEXITCODE -ne 0) { throw 'Go package tests failed' }

$tests = @(
  'MixedQuota'
  'EmptyRootsRejected'
  'ScanCommitOrder'
  'ExcludesChanged'
  'SplitScope'
  'PathInScope'
  'SearchScopeRestrictsDrive'
  'SearchScopeAppliesToGlob'
  'IsUpdateNow'
  'ExpandArgsPlaceholders'
  'CommandWordsMatchesAliases'
  'CommandResultUsesPlaceholders'
  'LaunchSpecWrapsScripts'
  'AppAliasNoFalseTop'
  'GlobSearchesFiles'
  'RegexModeMatchesPattern'
) -join '|'
go test -count=1 -timeout 90s ./cmd/baozi -run "^Test($tests)$"
if ($LASTEXITCODE -ne 0) { throw 'Launcher tests failed' }
