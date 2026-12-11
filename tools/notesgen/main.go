// notesgen 生成 Release 正文，给 .github/workflows/release.yml 的 notes 步骤用。
//
// 为什么不在工作流里直接 `git log -1 --pretty=%B` 写文件：
//
//  1. PowerShell 捕获多行输出拿到的是**字符串数组**，塞进 WriteAllText 时按
//     $OFS（默认空格）拼成一行 —— 实测 v0.5.9 的 Release 正文 538 字节、0 个换行，
//     客户端拿到的"更新日志"就是一坨连在一起的文字。这个坑不写测试兜不住。
//  2. 发布说明是给用户看的，提交正文是给自己看的，两者不该是同一份东西。
//     约定：提交正文里第一行只写 `---` 的那条分隔线，上方进 Release，下方留仓库。
//
// 用法：
//
//	go run ./tools/notesgen -o dist/notes.md -tag v0.5.10
package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// sep 是"用户向正文"与"技术细节"之间的分隔线。
const sep = "---"

func main() {
	out := flag.String("o", "dist/notes.md", "写到哪里")
	tag := flag.String("tag", "", "tag 名；提交正文取不到时用它的附注兜底")
	flag.Parse()

	body, err := gitOutput("log", "-1", "--pretty=%B")
	if err != nil || strings.TrimSpace(body) == "" {
		// 某些 CI（浅克隆、rebase 出来的提交）拿不到正文，退回 tag 的附注。
		if *tag != "" {
			if b, e := gitOutput("tag", "-l", "--format=%(contents)", *tag); e == nil {
				body = b
			}
		}
	}

	notes := userFacing(body)
	if notes == "" {
		// 分隔线写在最前面等于没写用户向正文，宁可把全文端上去，
		// 也不要发布一个空的 Release。
		notes = strings.TrimSpace(normalize(body))
	}
	if notes == "" {
		notes = "本次更新没有附带说明。"
	}

	if dir := dirOf(*out); dir != "" {
		_ = os.MkdirAll(dir, 0o755)
	}
	// 自己写文件：WriteFile 不写 BOM，也不用管 PowerShell 的默认编码。
	if err := os.WriteFile(*out, []byte(notes+"\n"), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "notesgen:", err)
		os.Exit(1)
	}
	fmt.Printf("发布说明 %d 字（%d 行）→ %s\n", len([]rune(notes)), strings.Count(notes, "\n")+1, *out)
}

// userFacing 取提交正文里给用户看的那一半：第一条只有 `---` 的行之前。
//
// 正文里没有分隔线时返回全文 —— 老提交都长这样，不能因为没写分隔线就丢说明。
// 分隔线在开头时返回空串，由调用方决定退回全文。
func userFacing(body string) string {
	lines := strings.Split(normalize(body), "\n")
	for i, line := range lines {
		if strings.TrimSpace(line) == sep {
			return strings.TrimSpace(strings.Join(lines[:i], "\n"))
		}
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// normalize 统一换行。git 在 Windows 上可能给 CRLF，混着会让 TrimRight 之类
// 的判断漏掉行尾，也会让客户端按 \n 切行时留下 \r。
func normalize(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
}

func dirOf(p string) string {
	if i := strings.LastIndexAny(p, `/\`); i > 0 {
		return p[:i]
	}
	return ""
}

func gitOutput(args ...string) (string, error) {
	out, err := exec.Command("git", args...).Output()
	return string(out), err
}
