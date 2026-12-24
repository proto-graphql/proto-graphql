# 判断の経緯: connect-go の service を Federation の subgraph にする設計

[設計の本文](./README.md) の付録である。本文には決まった形だけを書き、ここには、採らなかった案とその理由を残す。

- 期間: 2026-12-23 〜 2026-12-24
- 決定者: maintainer
- 関連する以前の設計: JS 版の [gRPC/Connect の service から GraphQL を作る設計](https://github.com/proto-graphql/proto-graphql-js/tree/main/docs/design/grpc-service-to-graphql)（2026-07）

## 決定の一覧

| # | 決めたこと | 本文の章 |
|---|---|---|
| 1 | subgraph を Go の server と同じプロセスに置く | 2 |
| 2 | plugin が変換結果を作り、runtime が解釈する | 3 |
| 3 | 変換ルールを Go で実装する | 3 |
| 4 | RPC を「親の型と field 名の組」に結び付ける | 4 |
| 5 | 型を GraphQL の型名で指し、専用の message を無くす | 5 |
| 6 | 共有できる型は明示する | 5 |
| 7 | ツールの責務は subgraph を作るところまで | 2 |
| 8 | service 1 つを subgraph 1 つにする | 2 |
| 9 | entity を返せる service は 1 つ | 5 |
| 10 | 第三者の message に特別な規則を置かない | 6 |
| 11 | subgraph に入る型は、到達できる型だけ | 6 |
| 12 | scalar は JS 版に合わせ、値の変換は登録させる | 6 |
| 13 | executor は専用に作る | 3 |
| 14 | 複合キーは扱わない | 5 |
| 15 | BatchGet 形の RPC の宣言で、推論をやめる | 8 |

## 1. subgraph を Go の server と同じプロセスに置く

- **採らなかった案**: JS 版の経路。Node.js のプロセスで subgraph を動かし、Connect の transport 越しに Go の server を呼ぶ。
- **理由**: Node.js のプロセスを足さず、各サービスのデプロイだけでスキーマの更新を完結させるため。

## 2. plugin が変換結果を作り、runtime が解釈する

- **採らなかった案 A**: 実行時に descriptor を読むだけの形（vanguard と同じ形）。
  - Go に埋め込まれる descriptor にはコメントが無い。コメントを使う変換ルール（nullability、入力と出力の出し分け、description）を再現できない。
- **採らなかった案 B**: スキーマごとに、resolver の Go のコードを生成する形（gqlgen など）。
  - 変換結果を解釈する形のほうが、サービス側に残る生成物が小さい。

## 3. 変換ルールを Go で実装する

- **採らなかった案**: JS 版の TypeScript の実装（codegen-core）が変換結果を出し、Go は読むだけにする形。
  - この案では、ルールの実装は 1 つのままになる。代わりに、Go の service のビルドに、Node.js 製の plugin が入る。
- **理由**: maintainer が Go での実装を選んだ。2 つの実装のずれは、この repo に置く適合テストの期待値で防ぐ。

## 4. RPC を「親の型と field 名の組」に結び付ける

- **採らなかった案 A**: `(graphql.rpc).federation.extend`（2026-07 の設計の形）。
- **採らなかった案 B**: `operation` に `FIELD` という種類を足す形。
- **理由**:
  - Query の field、Mutation の field、型の field に、本質的な違いは無い。親の型と field 名で一律に表せる。
  - 1 つの RPC を複数の field に出す場合は、宣言を繰り返しで受ければ済む。
  - 親の field の値を request に対応づける項目が、必ず要る。
  - `expose_field` は、GraphQL の field 名を表すようにも読めて分かりにくい。`response_field` にした。

## 5. 型を GraphQL の型名で指し、専用の message を無くす

- **採らなかった案**: message の完全修飾名で指し、他の subgraph の entity には、キーだけを持つ専用の message を書かせる形（2026-07 の決定 Q19）。
- **理由**:
  - 専用の message を書かせると、proto に GraphQL だけのための message が入り、Go などの生成物に使われない型が出る。
  - subgraph をまたぐ entity の同一性は、GraphQL の型名で決まる。
- **引き受けたこと**: キーは使う場所ごとに書く。同じ subgraph の中で食い違うと、エラーになる。
- **先行例**: `google.api.resource_reference` は、参照先を message の完全修飾名ではなく、API 上の識別名で指す。

## 6. 共有できる型は明示する

- **採らなかった案**: entity でない出力の型を、すべて自動で共有できる型にする形。
  - 別の概念なのに名前が同じ型が、エラーにならずに 1 つの型にまとめられる。

## 7. ツールの責務は subgraph を作るところまで

- **採らなかった案**: スキーマをファイルに出す仕組みや、commit 済みのスキーマと比べるテストの補助を、ツールが持つ形。
- **理由**: レジストリへの経路と composition の検査は、gateway を組む側の話である。

## 8. service 1 つを subgraph 1 つにする

- **採らなかった案**: server に登録した service の集合を、1 つの subgraph にする形。
  - 参照先が同じ subgraph にあるかどうかが、起動時まで決まらない。
  - ファイルごとの変換結果を、起動時に束ねる必要がある。
- **帰結**: subgraph の範囲がビルド時に決まり、誤りがほぼコード生成の時点で分かる。

## 9. entity を返せる service は 1 つ

- **採らなかった案**: 解決の RPC を持たない service では、その型を「キーからは解決できない型」として出す形。
  - 解決の RPC が無いことから、暗黙に導くことになる。
- **引き受けたこと**: 1 つの entity を複数の service が返す形は、今は使えない。

## 10. 第三者の message に特別な規則を置かない

- **採らなかった案**: scalar にするか共有できる型にするかの明示が無ければ、エラーにする形。
  - この規則は、変換結果を持たない message を対象に考えたものだった。service 1 つを subgraph 1 つにしたことで、plugin はすべての message を読めるようになり、対象が無くなった。

## 11. subgraph に入る型は、到達できる型だけ

- **JS 版との違い**: JS 版は proto のファイルにある message を、すべて型にする。
- **理由**: service 1 つを subgraph 1 つにすると、ファイル単位の規則では、import したファイルにある他の service の message まで subgraph に入る。

## 12. scalar は JS 版に合わせ、値の変換は登録させる

- 型の対応は、JS 版の既定の表（protobuf-es 用）に合わせた。
- 値の形式は、JS 版に定めが無い。JS 版は scalar の実装を利用者が登録する。公式に提供する実装は、日時の scalar だけである。
- **採らなかった案**: 値の形式を、proto3 の JSON の対応に固定する形。
- **理由**: JS 版と同じ構造（利用者が登録する）にそろえるため。

## 13. executor は専用に作る

- **採らなかった案**: gqlgen。スキーマごとに Go のコードを生成する方式で、変換結果を実行時に解釈する形と合わない。
- **理由**: resolver がすべて機械的なので、専用の executor で足りる。同じ階層の親をまとめて 1 回の RPC で解決できる。

## 14. 複合キーは扱わない

- キーは単一の field に限る。複合キーの指定は、コード生成のエラーにする。

## 15. BatchGet 形の RPC の宣言で、推論をやめる

- **採らなかった案**: 今の定義を残す形。request に繰り返しの field が 1 つだけなら、キーの一覧の field の指定を省略できる。response の側も同じである。
- **理由**: ほかの宣言から補う挙動であり、「暗黙的な挙動を置かない」という原則に合わない。
- **引き受けたこと**: 着地済みのオプションの定義と、JS 版のマージ済みの plugin（protoc-gen-dataloader）の振る舞いを変える。
