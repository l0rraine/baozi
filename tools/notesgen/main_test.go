package main

import "testing"

// 分隔线上方进 Release，下方的技术细节留在仓库里。
func TestUserFacingTakesPartAboveSeparator(t *testing.T) {
	body := "标题行\n\n" +
		"· 跨网互传不再转圈\n" +
		"· 设置页能看更新日志\n" +
		"\n---\n\n" +
		"信令配对死锁：peer_joined 只发给已在房间的连接……\n"
	got := userFacing(body)
	want := "标题行\n\n· 跨网互传不再转圈\n· 设置页能看更新日志"
	if got != want {
		t.Fatalf("userFacing:\n%q\n想要:\n%q", got, want)
	}
}

// 没写分隔线的老提交：整段都是说明，不能因为格式不新就丢。
func TestUserFacingWithoutSeparatorKeepsAll(t *testing.T) {
	body := "修掉转圈\n\n根因是配对逻辑有方向性死锁。\n"
	if got := userFacing(body); got != "修掉转圈\n\n根因是配对逻辑有方向性死锁。" {
		t.Fatalf("userFacing = %q", got)
	}
}

// 分隔线写在最前面 = 没写用户向正文，返回空串交给调用方退回全文。
func TestUserFacingSeparatorFirstIsEmpty(t *testing.T) {
	if got := userFacing("---\n只有技术细节\n"); got != "" {
		t.Fatalf("userFacing = %q，想要空串", got)
	}
}

// CRLF 和带空格的 --- 都要认。Windows 上 git 会给 CRLF。
func TestUserFacingTolerantOfCRLFAndSpaces(t *testing.T) {
	body := "给用户看\r\n\r\n  ---  \r\n\r\n内部细节\r\n"
	if got := userFacing(body); got != "给用户看" {
		t.Fatalf("userFacing = %q", got)
	}
}

// 真出过的事故：正文被压成一行（v0.5.9 的 538 字节 1 行）。
// 多段文字必须有换行，否则客户端按 \n 切行时整个塞进一行。
func TestNormalizeKeepsLineBreaks(t *testing.T) {
	in := "第一段\r\n\r\n第二段"
	got := normalize(in)
	if got != "第一段\n\n第二段" {
		t.Fatalf("normalize = %q", got)
	}
}
