package main

import (
	"image"
	"testing"
)

// 验证生产版 embed.FS 里样图路径拼接正确，且 dHash 自匹配能命中（B 通道的核心假设）。
func TestSpriteHashEmbedPathAndSelfMatch(t *testing.T) {
	const path = "frontend/dist/items/vanilla_Meowmere.png"
	f, err := assets.Open(path)
	if err != nil {
		t.Fatalf("embed 里打不开样图 %s：%v", path, err)
	}
	img, _, err := image.Decode(f)
	f.Close()
	if err != nil {
		t.Fatalf("样图解码失败：%v", err)
	}
	target := dHash(img)

	// 再打开同一张图，哈希应一致（模拟用户上传的就是样图本身）
	f2, err := assets.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	img2, _, err := image.Decode(f2)
	f2.Close()
	if err != nil {
		t.Fatal(err)
	}
	if d := hamming(target, dHash(img2)); d != 0 {
		t.Fatalf("同一张样图自匹配距离应为 0，实际 %d", d)
	}
}
