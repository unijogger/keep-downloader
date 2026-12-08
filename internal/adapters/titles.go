package adapters

// 给用户看的适配器名称 (sdk.Titled)。

func (p *WxVideoPlugin) Title() string      { return "微信视频号" }
func (p *WxArticlePlugin) Title() string    { return "微信公众号" }
func (p *DouyinPlugin) Title() string       { return "抖音" }
func (p *BilibiliPlugin) Title() string     { return "哔哩哔哩" }
func (p *XiaohongshuPlugin) Title() string  { return "小红书" }
func (p *YoutubePlugin) Title() string      { return "YouTube" }
func (p *ZhihuPlugin) Title() string        { return "知乎" }
func (p *NeteaseMusicPlugin) Title() string { return "网易云音乐" }
