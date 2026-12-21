package main

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func TestExtractTranscribedNames(t *testing.T) {
	text := "狂星之怒\n1. 钨钢飞刀\n彩虹猫之刃：一把剑\n无\nende"
	got := extractTranscribedNames(text)
	want := map[string]bool{"狂星之怒": false, "钨钢飞刀": false, "彩虹猫之刃": false}
	for _, n := range got {
		if _, ok := want[n]; ok {
			want[n] = true
		}
	}
	for n, hit := range want {
		if !hit {
			t.Fatalf("应提取到 %q，实际结果为 %v", n, got)
		}
	}
	for _, n := range got {
		if n == "无" || n == "ende" || n == "一把剑" {
			t.Fatalf("不应把 %q 当成物品名：%v", n, got)
		}
	}
}

func TestDHashAndHamming(t *testing.T) {
	// dHash 比较相邻像素相对亮度，纯色图没有结构信息，所以要用左明右暗 / 左暗右明的图案
	mk := func(leftBright bool) image.Image {
		img := image.NewRGBA(image.Rect(0, 0, 32, 32))
		for y := 0; y < 32; y++ {
			for x := 0; x < 32; x++ {
				bright := (x < 16) == leftBright
				c := color.RGBA{30, 30, 30, 255}
				if bright {
					c = color.RGBA{230, 230, 230, 255}
				}
				img.Set(x, y, c)
			}
		}
		return img
	}
	a := dHash(mk(true))
	b := dHash(mk(true))
	if a != b || hamming(a, b) != 0 {
		t.Fatalf("相同图片哈希应一致，a=%d b=%d", a, b)
	}
	// 明暗翻转的图应有明显差异（dHash 只比较相邻像素，翻转后主要是边界与整体梯度变化，
	// 距离不会到 64，但应明显大于相同图的 0）
	c := dHash(mk(false))
	if hamming(a, c) < 4 {
		t.Fatalf("明暗翻转的图应有明显差异，实际 %d", hamming(a, c))
	}
}

func TestDecodeBase64Image(t *testing.T) {
	// 动态生成一张合法的 4x4 PNG，避免硬编码 base64 校验和出错
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	b64 := base64.StdEncoding.EncodeToString(buf.Bytes())
	got, err := decodeBase64Image(b64)
	if err != nil || got.Bounds().Dx() != 4 {
		t.Fatalf("解析纯 base64 失败: %v", err)
	}
	got2, err := decodeBase64Image("data:image/png;base64," + b64)
	if err != nil || got2.Bounds().Dx() != 4 {
		t.Fatalf("解析带 data 前缀失败: %v", err)
	}
}
