package adapters

import "testing"

// fixture: mp.weixin 文章原始 HTML 里各元数据的确切格式, 值是虚构的。
// 微信改版导致这些格式漂移时, 本测试立刻失败 —— 避免"静默抓空"退化 (公众号名/时间/地点丢失
// 却无人察觉)。若真的漂移, 先用真实响应确认新格式再改正则, 不要凭空改。
const wxArticleMetaFixture = `
<script nonce="x">
  var biz = "MzAwMDAwMDAwMQ==" || "";
  var user_name = "gh_000000000001";
  var nickname = htmlDecode("示例公众号");
  var ct = "1767225600";
  var appuin = "" || "MzAwMDAwMDAwMQ==";
  var ipConfig = {
    ip_wording: {
      province_name: '江苏',
      city_name: '',
    }
  };
</script>
<meta property="og:image" content="https://mmbiz.qpic.cn/sz_mmbiz_jpg/abcDEF/0?wx_fmt=jpeg" />
`

func TestParseWxArticleMeta(t *testing.T) {
	nickname, userName, province, cover, publishTime := parseWxArticleMeta([]byte(wxArticleMetaFixture))

	if nickname != "示例公众号" {
		t.Errorf("nickname = %q, want 示例公众号", nickname)
	}
	if userName != "gh_000000000001" {
		t.Errorf("userName = %q, want gh_000000000001", userName)
	}
	if province != "江苏" {
		t.Errorf("province = %q, want 江苏", province)
	}
	if publishTime != 1767225600 {
		t.Errorf("publishTime = %d, want 1767225600", publishTime)
	}
	if cover != "https://mmbiz.qpic.cn/sz_mmbiz_jpg/abcDEF/0?wx_fmt=jpeg" {
		t.Errorf("cover = %q, unexpected", cover)
	}
}

// 缺字段时应优雅降级到零值, 不 panic, 不误报。
func TestParseWxArticleMetaMissing(t *testing.T) {
	nickname, userName, province, cover, publishTime := parseWxArticleMeta([]byte(`<html><body>no globals here</body></html>`))
	if nickname != "" || userName != "" || province != "" || cover != "" || publishTime != 0 {
		t.Errorf("expected all zero values, got %q %q %q %q %d", nickname, userName, province, cover, publishTime)
	}
}

// nickname 也可能不套 htmlDecode() 直接给字符串, 两种格式都要吃。
func TestParseWxArticleNicknamePlain(t *testing.T) {
	nickname, _, _, _, _ := parseWxArticleMeta([]byte(`var nickname = "直接字符串号";`))
	if nickname != "直接字符串号" {
		t.Errorf("nickname = %q, want 直接字符串号", nickname)
	}
}
