# typecompat — 合成类型语言的离线兼容校验

题面见 `task/PROMPT.txt`。本仓库用 Windows 上的 **Go 标准库**（无第三方依赖）实现一个
完全离线的类型兼容校验器：它只操作**本地模拟的字节符号**，从不生成真实序列化载荷。

## 它解决的问题

内部消息组件用一套自造的、完全合成的类型语言声明可解码字段。验收报告声称"迁移后旧
权限仍相同"，却漏掉一种情况：**解码端跳过一个未知字段后，后续丢失的标签会改变有效的
接收范围**。本工具枚举两个 schema 版本各自接受的符号序列集合，给出：

- 新旧接收集合是否相同；
- 不对称差异（only-old / only-new）；
- 最短语义差异（按符号数排序的见证序列）；
- 每个见证途经的字段路径，以及拒绝侧的具体原因。

## 类型语言特性

带长度边界的字段图、枚举联合（union，按 label 派发，分支允许同名）、可缺省字段
（`opt`）、显式不允许的扩展区（`reserve`）、以及传递的最小可信来源约束（`require` +
单调 `src` 标记）。类型按名引用，**允许循环**。

```
schema demo root M
message M require 1 {
    1 a i32
    2 note str len 0..2 opt
    3 pick U len 3..4 opt
    reserve 9
}
union U {
    branch 1 arm i32
    branch 2 arm i32
}
```

## 符号与长度语义

`token.go` 定义六类抽象符号：`tag / len / label / val / src / end`。长度采用**全包含
前缀分帧**：`len n` 表示该帧在其外层流上恰好跨越 n 个符号（嵌套帧整体计入）。`len`
前缀本身属于外层流，不计入它所开启的内容帧。

关键的**截断规则**：未知字段先读 `len`，随后该数量的符号全部惰性跳过；出现在跳过区内
的 `tag`/`label` 绝不会被外层消息继承（既不能满足必填字段，也不会触发重复标签）。

## 代码结构

| 文件 | 职责 |
| --- | --- |
| `schema.go` | 类型模型、引用解析与图校验（循环合法） |
| `parse.go` | 行式语法解析（支持行内花括号、注释、BOM） |
| `token.go` | 抽象字节符号定义与渲染 |
| `decode.go` | 可快照/恢复的流式接受器（显式帧状态机） |
| `enum.go` | 剪枝 DFS 穷举 + 全字母暴力小模型 oracle |
| `compare.go` | 两版本接收集合比较、最短见证与字段路径 |
| `fingerprint.go` | 深度截断的规范语义指纹（循环在回边处切断） |
| `graph.go` | 反向依赖闭包与增量子图重算一致性校验 |
| `fixture.go` | 读取仓库自带合成参数 `fixture.json` |
| `cmd/typecompat` | 离线 CLI |

## 穷举策略与互验

- **剪枝引擎**：按当前帧类型只枚举合法候选符号，并以最大长度为界。它**不合并**经由
  不同符号前缀到达的相同接受状态——接收集合比较针对的是具体序列，两个不同前缀即便落到
  同一状态也是不同见证，必须都保留。
- **全字母暴力 oracle**：对每个长度做完整笛卡尔积并独立判定，作为小模型的对照。
  `TestPrunedMatchesBruteForce` 等用例验证两引擎在紧凑字母表上逐序列一致、且覆盖每一个
  正长度。

## 增量重算

`RecomputeIncremental` 替换单个声明后，沿反向依赖求出受影响闭包：闭包内的子图指纹必须
与整图重算一致，闭包外的声明指纹必须保持不变（`TestIncrementalSubgraphEqualsFullRecompute`
在 40 个共享类型的大图上验证）。

## 运行

```powershell
go test ./... -count=1     # 全部离线测试（不产生任何真实载荷）
go run ./cmd/typecompat                       # 内置迁移差异 demo
go run ./cmd/typecompat -old old.txt -new new.txt -max 8
```
