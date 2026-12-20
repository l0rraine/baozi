package main

import (
	"strings"

	"baozi/internal/index"
	"baozi/internal/search"
)

// searchAll 把命令、已安装应用、索引条目放在一起打分排序。
func (a *application) searchAll(q string) []search.Result {
	// 正则模式是另一条路：不拼音、不模糊、不打分档。这里一分流，下面所有
	// "token / 子序列 / 拼音" 的逻辑对它就完全不参与。
	if a.regexOn {
		return a.searchRegex(q)
	}
	// 作用域：`c:\ baozi` 把头一段路径剥出来，限定只在这个盘/目录里找，
	// 剩下的词照旧在文件名上做"与"。剥不出来 scope 为空，下面照旧。
	// 见 scope.go：为什么必须单独处理（空格 + 文件名不可能含冒号）。
	scope, rest := splitScope(q)
	// 通配符也走"模式"那条路：`*.pdf` 里的 `*` 在模糊模式里是普通字符，
	// 子串预筛会要求文件名里真有一个星号，结果一条候选都进不来（用户看到的就是
	// "搜不到"）。见 search.HasGlob 的口径：只有 `*`/`?` 才改道。
	if search.HasGlob(rest) {
		return a.searchGlob(q, rest, scope)
	}
	lowQ := strings.ToLower(rest)
	tokens := strings.Fields(lowQ)
	weights := search.Weights(a.cfg.Search.Weights)

	results := make([]search.Result, 0, 256)

	// 1) 自定义命令：激活词（主词或别名）整词命中优先（Listary 式）
	for _, cmd := range a.cfg.Commands {
		// 限了盘/目录就不让命令参与：命令不是"某个盘里的文件"，限了还冒出来
		// 一条，用户会以为作用域没生效。
		if scope != "" {
			continue
		}
		words, ok := commandWords(cmd, rest)
		if !ok {
			continue
		}
		dir := a.lastFollowDir()
		args := expandArgs(cmd.Args, words, dir)
		results = append(results, search.Rank(weights, a.cfg.Search.TypeOrder, search.Result{
			Item: search.Item{
				Name:     cmd.Name,
				Path:     cmd.Exec,
				Hint:     "命令：" + cmd.Exec + " " + strings.Join(args, " "),
				Kind:     search.KindCommand,
				Command:  cmd.Exec,
				Args:     args,
				Dir:      expandTemplate(cmd.Dir, words, dir),
				KeepOpen: cmd.KeepOpen,
			},
			// 命令不是文件，没有"打开历史"，给一个固定的存在感；
			// 命令之间本来就在同一段里，这项只影响命令内部的先后。
			Frequency: 0.5,
			Accuracy:  1,
		}))
	}

	// 2) 已安装应用：名字（含拼音）一路，产品名一路，取分高的那个。
	// 不把 Path 交给匹配器——理由见 search.AppAlias。
	if apps := a.apps.Load(); apps != nil {
		for i, app := range *apps {
			// 作用域对应用同样生效：`d:\ vscode` 不该把装在 C 盘的 VS Code 掺进来。
			if !pathInScope(app.Path, scope) {
				continue
			}
			acc, ok := search.AccuracyPy(lowQ, app.Name, "", app.initials, app.full)
			if app.alias != "" {
				if alt, ok2 := search.AccuracyAlias(lowQ, app.alias); ok2 && alt > acc {
					acc, ok = alt, true
				}
			}
			if !ok {
				continue
			}
			freq, opens := a.hist.ScoreCount(app.Path)
			results = append(results, search.Rank(weights, a.cfg.Search.TypeOrder, search.Result{
				Item: search.Item{
					Name:     app.Name,
					Path:     app.Path,
					Ext:      ".exe",
					Kind:     search.KindApp,
					Hint:     "应用",
					AppIndex: i,
				},
				Frequency: freq,
				Opens:     opens,
				Accuracy:  acc,
			}))
		}
	}

	// 3) 索引条目
	tab := a.cat.Load()
	if tab == nil || tab.Len() == 0 {
		return a.finish(results)
	}
	// 只有作用域、没有关键词（`d:\work\`）是合法的"看看这个目录里有什么"，
	// 所以这里不再因为 tokens 为空就直接返回；真正的空查询在更外层就走了
	// historyResults，到不了这段。
	byPath := strings.ContainsAny(rest, `\/`)
	scopeF := newScopeFilter(tab, scope)
	matched := 0
	for i := 0; i < tab.Len(); i++ {
		// 便宜的先跑：名字预筛（字节级的子串，零分配）比 PathOf 便宜两个量级。
		// 反过来先判作用域的话，每条查询都要对全表拼一次路径，179 万条会明显卡。
		if !byPath {
			if !tab.Hits(i, tokens) && !pyContains(tab.PyOf(i), tokens) {
				// 拼音查询（dbgz）在名字里当然找不到字面，得靠预存的拼音首字母串放行
				continue
			}
			// 作用域判定按父目录缓存：同一目录下成千上万条只拼一次路径。
			// 它排在墓碑判定之前 —— 浏览某个目录时（`c:\work\`）所有条目都能过
			// 名字预筛，先判墓碑就要对全表顺父链上溯一遍，450ms 白花。
			if !scopeF.has(int32(i)) {
				continue
			}
			if tab.Dead(int32(i)) {
				// 墓碑/被删目录的子条目。放在预筛之后才划算：全表上溯一遍要多花
				// 几十毫秒，而这里每条查询只有几十个候选。
				// （按路径查的那条分支走 PathOf，它自带同样的判定）
				continue
			}
		}
		var path string
		if byPath || scope != "" {
			path = tab.PathOf(int32(i))
			if byPath && !strings.Contains(strings.ToLower(path), lowQ) {
				continue
			}
			if byPath && !pathInScope(path, scope) {
				continue
			}
		}
		name := tab.Name(i)
		// 有作用域时把 path 也交给匹配器：`c:\ baozi` 想搜的既有名字叫 baozi 的，
		// 也有 C 盘里那个 baozi 目录下的东西（目录名命中算 0.62）。
		acc, ok := search.AccuracyPy(lowQ, name, path, tab.PyOf(i), "")
		if !ok {
			continue
		}
		if path == "" {
			path = tab.PathOf(int32(i))
		}
		freq, opens := a.hist.ScoreCount(path)
		ext := tab.Ext(i)
		results = append(results, search.Rank(weights, a.cfg.Search.TypeOrder, search.Result{
			Item: search.Item{
				Name: name,
				Path: path,
				Ext:  ext,
				Kind: toSearchKind(tab.KindOf(int32(i))),
				Hint: tab.Dir(int32(i)),
			},
			Frequency: freq,
			Opens:     opens,
			Accuracy:  acc,
		}))
		matched++
		if matched >= 5000 { // 上限保护：极端宽泛查询不至于卡死
			break
		}
	}
	return a.finish(results)
}

// maxRegexHits 是正则模式收集结果的上限。模糊搜索那边是 5000（子串预筛本身就很窄），
// 正则命中面更宽（`\.log$` 就是八千多条），收得太少会在排序之前就把该在前面的丢掉。
const maxRegexHits = 20000

// searchRegex 是正则模式的搜索：把整串查询当 Go 正则，只做**精确匹配**。
// 不叠拼音、不叠模糊子序列、不做准确度分档 —— 用户写了模式，命中与否他说了算，
// 准确度一律 1.0，排序只剩频次与类型这两项。
//
// 只匹配**文件名**。普通模式靠"查询里有没有 \ 或 /"来决定要不要匹配路径，
// 正则里的反斜杠到处都是（`\.log$`），那个判断在这里不成立；想按路径找就自己写
// 目录部分的模式。代价是路径匹配（PathOf 顺父链还原，很贵）在这条路上完全不发生。
func (a *application) searchRegex(q string) []search.Result {
	// 正则不剥作用域：`\.log$`、`c:\temp` 这类模式里的反斜杠是语法，
	// 剥掉会把模式改坏。想要作用域请用普通模式或通配符模式。
	return a.searchPattern(patternQuery{raw: q, q: q}, false)
}

// searchGlob 是通配符模式的搜索：`*.pdf` 这类输入。翻译成正则后与正则模式
// **共用同一条路径**（同一套预筛、同一套收集上限、同样按频次与类型排序），
// 差别只在"模式从哪来"。见 internal/search/glob.go。
func (a *application) searchGlob(raw, q, scope string) []search.Result {
	return a.searchPattern(patternQuery{raw: raw, q: q, scope: scope}, true)
}

// patternQuery 是模式型查询的三个字段：raw 是用户输入的原文（"查询有没有变"的
// 判定要用它，剥掉作用域后的 q 已经和 a.query 对不上了），q 是要编译的模式，
// scope 是剥出来的路径作用域。
type patternQuery struct {
	raw   string
	q     string
	scope string
}

// searchPattern 是两条"模式型查询"共用的一段：编译模式 → 命令/应用/索引逐个 Match。
// glob 为 true 时编译通配符，否则编译 Go 正则。
func (a *application) searchPattern(pq patternQuery, glob bool) []search.Result {
	scope := pq.scope
	var (
		rx  *search.Regex
		err error
	)
	if glob {
		rx, err = search.CompileGlob(pq.q)
	} else {
		rx, err = search.CompileRegex(pq.q)
	}
	if err != nil {
		// 语法错误必须显式说：否则用户看到空结果会以为"模式没生效"。
		a.setPatternErr(pq.raw, err.Error())
		return nil
	}
	a.setPatternErr(pq.raw, "")

	weights := search.Weights(a.cfg.Search.Weights)
	acc := search.RegexAccuracy
	results := make([]search.Result, 0, 256)

	// 1) 自定义命令：按名字匹配。普通模式那套"激活词"在正则里没有意义。
	// 限了作用域就不参与，理由同 searchAll。
	for _, cmd := range a.cfg.Commands {
		if scope != "" {
			continue
		}
		name := []byte(cmd.Name)
		if !rx.Maybe(name) || !rx.Match(name) {
			continue
		}
		dir := a.lastFollowDir()
		results = append(results, search.Rank(weights, a.cfg.Search.TypeOrder, search.Result{
			Item: search.Item{
				Name:     cmd.Name,
				Path:     cmd.Exec,
				Hint:     "命令：" + cmd.Exec,
				Kind:     search.KindCommand,
				Command:  cmd.Exec,
				Args:     expandArgs(cmd.Args, nil, dir),
				Dir:      expandTemplate(cmd.Dir, nil, dir),
				KeepOpen: cmd.KeepOpen,
			},
			Frequency: 0.5,
			Accuracy:  acc,
		}))
	}

	// 2) 已安装应用：只认名字。拼音首字母 / 全拼在这条路上一次都不查。
	if apps := a.apps.Load(); apps != nil {
		for i, app := range *apps {
			if !pathInScope(app.Path, scope) {
				continue
			}
			name := []byte(app.Name)
			if !rx.Maybe(name) || !rx.Match(name) {
				continue
			}
			freq, opens := a.hist.ScoreCount(app.Path)
			results = append(results, search.Rank(weights, a.cfg.Search.TypeOrder, search.Result{
				Item: search.Item{
					Name:     app.Name,
					Path:     app.Path,
					Ext:      ".exe",
					Kind:     search.KindApp,
					Hint:     "应用",
					AppIndex: i,
				},
				Frequency: freq,
				Opens:     opens,
				Accuracy:  acc,
			}))
		}
	}

	// 3) 索引条目
	tab := a.cat.Load()
	if tab == nil || tab.Len() == 0 {
		return a.finish(results)
	}
	matched := 0
	for i := 0; i < tab.Len(); i++ {
		// 全量扫一条不筛的正则要几百毫秒，用户早换关键字了就别把这遍跑完：
		// refilter 每敲一个键都会起一个 goroutine，旧的不退出就会互相抢 CPU。
		if i&2047 == 0 && strings.TrimSpace(a.query) != pq.raw {
			return nil
		}
		name := tab.NameBytes(i)
		if !rx.Maybe(name) || !rx.Match(name) {
			continue
		}
		// 命中之后再判墓碑：正则能命中几千条，上溯这几千次约 1ms，
		// 放在预筛之前就对 179 万条都做了。
		if tab.Dead(int32(i)) {
			continue
		}
		path := tab.PathOf(int32(i))
		if !pathInScope(path, scope) {
			continue
		}
		ext := tab.Ext(i)
		freq, opens := a.hist.ScoreCount(path)
		results = append(results, search.Rank(weights, a.cfg.Search.TypeOrder, search.Result{
			Item: search.Item{
				Name: tab.Name(i),
				Path: path,
				Ext:  ext,
				Kind: toSearchKind(tab.KindOf(int32(i))),
				Hint: tab.Dir(int32(i)),
			},
			Frequency: freq,
			Opens:     opens,
			Accuracy:  acc,
		}))
		matched++
		if matched >= maxRegexHits {
			break
		}
	}
	return a.finish(results)
}

// setPatternErr 记住（或清空）上一次"模式型查询"的编译错误。
// 和 refilter 一样校验查询没变：搜索在后台 goroutine 里跑，回来时用户可能已经改了输入。
func (a *application) setPatternErr(q, msg string) {
	if a.panel == nil {
		a.patternErr = msg
		return
	}
	a.panel.Update(func() {
		if strings.TrimSpace(a.query) == q {
			a.patternErr = msg
		}
	})
}

func (a *application) truncate(results []search.Result) []search.Result {
	max := a.cfg.Search.MaxResults
	if max > 0 && len(results) > max {
		return results[:max]
	}
	return results
}

// finish 是搜索的最后一步：排序 → 按配额截到 MaxResults。
//
// 这里不再调用 search.Balance（打散应用的连续块）。类型现在是硬分段，
// 再交错等于把文件硬塞回应用前面，正好和"输 qq 先看到 QQ"相反；
// "输入 d 只显示应用"由 truncateMixed 的保底名额兜住——80 条里始终留 20 条给非应用。
func (a *application) finish(results []search.Result) []search.Result {
	search.Sort(results)
	return a.truncateMixed(results)
}

// truncateMixed 按配额截断：应用最多占 (max - 非应用保底) 条，剩下的名额强制留给文件/目录。
// max<=0 或结果本来就不超限时原样返回。
func (a *application) truncateMixed(results []search.Result) []search.Result {
	limit := a.cfg.Search.MaxResults
	if limit <= 0 || len(results) <= limit {
		return results
	}
	// search.Sort 把应用放在最前。只复制要展示的结果，避免保留数千项候选的底层数组。
	apps := 0
	for apps < len(results) && results[apps].Kind == search.KindApp {
		apps++
	}
	reserve := min(limit/4, len(results)-apps)
	take := min(apps, limit-reserve)
	out := make([]search.Result, 0, limit)
	out = append(out, results[:take]...)
	return append(out, results[apps:apps+limit-take]...)
}

func toSearchKind(k index.Kind) search.Kind {
	if k == index.KindDir {
		return search.KindDir
	}
	return search.KindFile
}

// pyContains 是拼音预筛：名字的拼音首字母串里包含全部 token 才放行。
// 只做"包含"不做散落子序列——后者在百万条目上太贵，收益也低。
// 只做"包含"不做散落子序列——后者在百万条目上太贵，收益也低。
func pyContains(py string, tokens []string) bool {
	if py == "" {
		return false
	}
	for _, t := range tokens {
		if !isAlphaNum(t) || !strings.Contains(py, t) {
			return false
		}
	}
	return true
}

func isAlphaNum(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			continue
		}
		return false
	}
	return true
}
