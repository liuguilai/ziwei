# 字体

PDF 使用的 Noto Sans CJK 子集放在 `internal/pdf/font/NotoSansCJK-Regular.ttf`，随二进制嵌入。

- 来源：Noto Sans SC Regular（Noto CJK Sans 2.004 的 `18_NotoSansSC.zip`）。
- 许可：SIL Open Font License 1.1，全文见 `internal/pdf/font/OFL-LICENSE.txt`。
- 官方文件是 CFF 轮廓的 OTF。gopdf 需要 glyf 轮廓，因此用 fontTools 取出 U+4E00–U+9FFF 与常用标点后再转成 TTF。
- 这个子集同时包含繁体与简体常用码位。扩展 B 与生僻字不在范围内。
