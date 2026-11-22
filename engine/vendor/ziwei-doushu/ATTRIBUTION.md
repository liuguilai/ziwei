# 冻结的排盘算法

本目录是 https://github.com/Renhuai123/ziwei-doushu 在提交 `39c0abd3b8dac609975dddfadd4d4e1d3a978deb`（2026-11-21）的算法源码副本，外加星叙自己的 `engine/src/entry.ts` 入口。

- 代码许可：MIT。版权声明见同目录 `LICENSE`（Copyright (c) 2026 紫微研究）。修改处只限入口包装：剥离依赖运行时钟的 `currentAge`，并导出稳定 JSON。宫位与星曜计算仍调用上游 `generateChart`。
- 运行依赖 `iztro@2.5.8`（MIT）与 `lunar-javascript@1.7.7`（MIT），由构建脚本打进 `engine/dist/chart-engine.js`。生产进程不运行 Node。
- 未纳入本目录：上游 `docs/` 原话（CC BY-NC-SA，不用于本商业产品）、`STAR_DB`（上游为空对象，不假装是知识库）、v3/v4 数据集压缩包、以及任何会把出生资料放进 URL 的分享方案。
- 数据集若将来引用，须按仓库 `DATASET-LICENSE` 的 CC BY 4.0 署名，并排除课程引文。本仓库当前没有装入该数据集。
