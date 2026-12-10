package adapters

import "testing"

// 示例数据照着真实响应的结构写, 内容全部虚构: 不要把自己的账号信息或别人的内容提交进来。
// 数据长的时候放进 testdata/。
const examplePostJSON = `{
	"id": "p1", "title": "河边的清晨", "text": "河边的清晨 #散步", "author": "测试作者",
	"cover": "https://video-cdn.example/p1.jpg", "video": "https://video-cdn.example/p1.mp4?sign=abc", "duration": 12.5
}`

func TestExample(t *testing.T) {
	s := newShell(&ExamplePlugin{})
	const url = "https://www.video.example/api/post/detail?id=p1"
	s.get(t, url, "application/json", examplePostJSON)
	s.get(t, url, "application/json", examplePostJSON) // 再打开一次, 不重复列出

	m := s.wait(t, 1)[0]
	if m.Url != "https://video-cdn.example/p1.mp4?sign=abc" || m.Title != "河边的清晨" || m.Author != "测试作者" ||
		m.Duration != 12.5 || m.CanonicalURL != "https://www.video.example/post/p1" || !m.Played {
		t.Errorf("条目不对: %+v", m)
	}
}
