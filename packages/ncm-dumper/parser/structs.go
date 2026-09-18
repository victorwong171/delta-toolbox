package parser

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// Album 代表专辑元数据信息
type Album struct {
	Id       any    `json:"albumId"`
	Name     string `json:"album"`
	CoverUrl string `json:"albumPic"`
}

// Artist 代表艺术家/歌手元数据信息
type Artist struct {
	Name string
	Id   any
}

// UnmarshalJSON 实现了对 Artist 结构的鲁棒反序列化，能够兼容处理各种格式的歌手元数据（如经典的 [name, id] 数组、纯对象或单字符串形式）
func (a *Artist) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return fmt.Errorf("empty json data")
	}

	switch trimmed[0] {
	case '[':
		// 1. 尝试解析为经典的数组形式 [name, id]，优先使用固定大小数组 [2]any 规避 []interface{} 动态切片堆分配
		var tuple [2]any
		if err := json.Unmarshal(trimmed, &tuple); err == nil {
			if nameStr, ok := tuple[0].(string); ok {
				a.Name = nameStr
			} else {
				a.Name = fmt.Sprintf("%v", tuple[0])
			}
			a.Id = tuple[1]
			return nil
		}
		// 备用：传统 []interface{} 鲁棒兜底
		var v []interface{}
		if err := json.Unmarshal(trimmed, &v); err == nil && len(v) >= 2 {
			if nameStr, ok := v[0].(string); ok {
				a.Name = nameStr
			} else {
				a.Name = fmt.Sprintf("%v", v[0])
			}
			a.Id = v[1]
			return nil
		}
	case '"':
		// 2. 尝试解析为单一字符串形式
		if err := json.Unmarshal(trimmed, &a.Name); err == nil {
			a.Id = nil
			return nil
		}
	case '{':
		// 3. 尝试解析为标准对象结构 {"name": "...", "id": ...}
		var obj struct {
			Name string `json:"name"`
			Id   any    `json:"id"`
		}
		if err := json.Unmarshal(trimmed, &obj); err == nil {
			a.Name = obj.Name
			a.Id = obj.Id
			return nil
		}
	}

	return fmt.Errorf("failed to unmarshal Artist from %s", string(trimmed))
}

// Meta 代表音频轨道的全局元数据信息（包括歌曲ID、歌曲名、专辑、歌手、码率、时长与格式）
type Meta struct {
	Id       any    `json:"musicId"`
	Name     string `json:"musicName"`
	*Album   `json:",inline"`
	Artists  []Artist `json:"artist"`
	BitRate  any      `json:"bitrate"`
	Duration any      `json:"duration"`
	Format   string   `json:"format"`
	Comment  string   `json:"-"`
}

// UnmarshalJSON 实现了对 Meta 结构的鲁棒反序列化，能够兼容不同层级和形态的歌手嵌套元数据（如数组嵌套、纯对象嵌套或简单字符串）
func (m *Meta) UnmarshalJSON(data []byte) error {
	type Alias Meta
	// 快轨：优先尝试单趟直接反序列化（标准 [ [name, id], ... ] 歌手列表），规避 json.RawMessage 堆内存复制
	if err := json.Unmarshal(data, (*Alias)(m)); err == nil {
		return nil
	}

	// 慢轨：兜底处理非标准嵌套形态（如纯对象、单字符串等）
	var aux struct {
		Artists json.RawMessage `json:"artist"`
		*Alias
	}
	aux.Alias = (*Alias)(m)

	if err := json.Unmarshal(data, &aux); err != nil {
		return err
	}

	trimmed := bytes.TrimSpace(aux.Artists)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}

	if trimmed[0] == '[' {
		return json.Unmarshal(trimmed, &m.Artists)
	}

	var art Artist
	if err := json.Unmarshal(trimmed, &art); err == nil {
		m.Artists = []Artist{art}
		return nil
	}

	var str string
	if err := json.Unmarshal(trimmed, &str); err == nil {
		m.Artists = []Artist{{Name: str, Id: nil}}
		return nil
	}

	return nil
}
