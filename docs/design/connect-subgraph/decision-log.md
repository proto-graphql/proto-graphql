# 判断の経緯: connect-go の service を Federation の subgraph にする設計

[設計の本文](./README.md) の付録である。本文には決まった形だけを書き、ここには、採らなかった案とその理由を残す。

- 期間: 2026-12-23 〜 2026-12-29
- 決定者: maintainer
- 関連する以前の設計: JS 版の [gRPC/Connect の service から GraphQL を作る設計](https://github.com/proto-graphql/proto-graphql-js/tree/main/docs/design/grpc-service-to-graphql)（2026-07）

46 で、基準の仕様を Apollo Federation 2 から GraphQL Federation 仕様に切り替えた。それより前の決定のうち、置き換わったものには、項目の先頭に注記を付けてある。注記のある項目の「entity を解決する RPC」や `_entities` は、切り替えの前の用語である。

57 で、Apollo Federation 2 の方式も出せるようにした。46 から 56 までの決定は、GraphQL Federation 仕様の方式の決まりとして読む。Apollo の方式で変わる点は、注記と 57 以降に書く。

64 で、Apollo Federation 2 の方式（`apollo2`）を主の方式とし、GraphQL Federation 仕様の方式（`graphql`）を実験的な方式と位置づけた。

## 決定の一覧

| # | 決めたこと | 本文の章 |
|---|---|---|
| 1 | subgraph を Go の server と同じプロセスに置く | 2 |
| 2 | plugin が変換結果を作り、runtime が解釈する | 3 |
| 3 | 変換ルールを Go で実装する | 3 |
| 4 | RPC を「親の型と field 名の組」に結び付ける | 4 |
| 5 | 型を GraphQL の型名で指し、専用の message を無くす | 5 |
| 6 | 共有できる型は明示する | 5 |
| 7 | ツールの責務は subgraph を作るところまで（一部を 53 で置き換え） | 2 |
| 8 | service 1 つを subgraph 1 つにする | 2 |
| 9 | entity を返せる service は 1 つ（48・49 で置き換え） | 5 |
| 10 | 第三者の message に特別な規則を置かない | 6 |
| 11 | subgraph に入る型は、到達できる型だけ | 6 |
| 12 | scalar は JS 版に合わせ、値の変換は登録させる | 6 |
| 13 | executor は専用に作る | 3 |
| 14 | 複合キーは扱わない | 5 |
| 15 | BatchGet 形の RPC の宣言で、推論をやめる | 8 |
| 16 | 無い型を親にする宣言では、受け渡しを必須にする | 4 |
| 17 | 複数件を返す BatchGet 形の RPC を型の field に使える | 4 |
| 18 | キーの一覧の field を 2 か所に書かせる | 4 |
| 19 | 範囲を超えた 32-bit の整数は実行時のエラー | 6 |
| 20 | 結果が無い親には、null か空の list を返す | 4 |
| 21 | 複数件を返す RPC では entity を解決できない（48・49 で置き換え） | 5 |
| 22 | BatchGet 形の field では、戻り値の取り出しを書けない | 4 |
| 23 | BatchGet 形の list の field は、null を許さない | 4 |
| 24 | 結果の一覧の null の指定は、型の field に関係させない | 4 |
| 25 | 入力の oneof を OneOf Input Object にする | 6 |
| 26 | Federation 2.0 を宣言する（46・54 で置き換え、`apollo2` は 57・61） | 3 |
| 27 | 標準の scalar の書式を決める | 6 |
| 28 | plugin・runtime・生成物の名前を決める | 3 |
| 29 | 変換結果をバージョン付きの JSON にする | 3 |
| 30 | 変換結果と server を mount のときに照合する | 7 |
| 31 | plugin が知らない引数はエラーにする（58 で追加） | 8 |
| 32 | HTTP は POST の JSON だけを受ける（理由の一部を 53 で置き換え） | 3 |
| 33 | まとめて呼ぶ単位を、field の位置にする（48 で追加） | 3 |
| 34 | 応答とエラーを、実行の順に依らせない | 3 |
| 35 | RPC のエラーの見せ方を、Connect の HTTP に合わせる（48 で例外を追加） | 3 |
| 36 | response のヘッダを、GraphQL の応答に載せない | 3 |
| 37 | `float` は 32-bit の最短の表記で出す | 6 |
| 38 | entity の解決の誤りは、その位置だけに留める（48・54 で置き換え、`apollo2` は 61） | 5 |
| 39 | 1 件を返す RPC の重複した結果は、エラーにする（用語を 48 で置き換え） | 4、5 |
| 40 | 未設定のキーとゼロ値のキーの扱い（一部を 48 で置き換え） | 4、5 |
| 41 | 繰り返しの参照は、要素の null を許さない | 5 |
| 42 | キーの型を、string と整数に限る | 5 |
| 43 | 名指しする field の条件を、request と response で分ける | 4、8 |
| 44 | すべてのオプションの扱いを決める | 8 |
| 45 | 値を作れない入力の型は、コード生成のエラーにする | 6、7 |
| 46 | GraphQL Federation 仕様を基準にする（57 で変更、64 で位置づけを変更） | 2、付録 B |
| 47 | entity の入口を、lookup の指定を付けた Query の field にする | 5 |
| 48 | lookup に使える RPC を、Get 形と BatchGet 形の 2 つにする | 5 |
| 49 | lookup の引数と戻り値の形を決める | 5 |
| 50 | field を足す型には、lookup を自動で足す（`apollo2` は 61） | 5 |
| 51 | 他の subgraph の型のキーは、proto の型もそろえる | 5 |
| 52 | Query の field が無い service は、コード生成のエラーにする（60 で理由を追加） | 3 |
| 53 | SDL を、plugin がファイルで出す（中身は 61） | 2、3 |
| 54 | runtime から、Apollo Federation の専用の field と型を無くす（57・61 で変更） | 2、3 |
| 55 | lookup の切り替えに合わせて、入れないものを決める | 9 |
| 56 | 出力のパスの重なりを、コード生成のエラーにする | 3、7 |
| 57 | 出力の方式を 2 つにする（64 で位置づけを変更） | 2、5 |
| 58 | 方式は、plugin の引数で指定する | 2、8 |
| 59 | 方式の指定を必須にし、既定を置かない（66 で理由を追加） | 2、7、8 |
| 60 | proto のオプションと検査を、方式によらず同じにする（67 で追加） | 2、5、7 |
| 61 | 方式で変えるのは、SDL の形と、runtime の専用の field だけにする | 5 |
| 62 | 方式を変換結果に載せ、runtime はそれに従う | 2、3 |
| 63 | runtime が使う名前は、どちらの方式でも使えないようにする（67 で追加） | 7、8 |
| 64 | GraphQL Federation 仕様の方式を、実験的な方式と位置づける | 2、5 |
| 65 | 仕様の方式を、ほかの部分から切り離す | 5 |
| 66 | 方式の引数は、選べる値が 1 つの時点から必須にする | 2、8 |
| 67 | 検査は、最初から両方の方式を前提にする | 3、7、8 |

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

> **置き換え（2026-12-28）**: SDL のファイルを出さないという部分は、53 で置き換わった。レジストリへの経路と composition の検査を扱わないことは、変わらない。

- **採らなかった案**: スキーマをファイルに出す仕組みや、commit 済みのスキーマと比べるテストの補助を、ツールが持つ形。
- **理由**: レジストリへの経路と composition の検査は、gateway を組む側の話である。

## 8. service 1 つを subgraph 1 つにする

- **採らなかった案**: server に登録した service の集合を、1 つの subgraph にする形。
  - 参照先が同じ subgraph にあるかどうかが、起動時まで決まらない。
  - ファイルごとの変換結果を、起動時に束ねる必要がある。
- **帰結**: subgraph の範囲がビルド時に決まり、誤りがほぼコード生成の時点で分かる。

## 9. entity を返せる service は 1 つ

> **置き換え（2026-12-28）**: 48 と 49 で置き換わった。entity を返す service に求めるのは、その lookup を 1 つ持つことである。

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

## 16. 無い型を親にする宣言では、受け渡しを必須にする

- **採らなかった案**: 親からの受け渡しの無い宣言を許す形。
- **理由**: その service に無い型のキーは、受け渡しの渡す元から決まる。受け渡しが無いと、キーを決められない。

## 17. 複数件を返す BatchGet 形の RPC を型の field に使える

- **採らなかった案**: 型の field に使える BatchGet 形の RPC を、1 つのキーに 1 件を返すものに限る形。
- **理由**: 1 対多の field でも、親が何件あっても 1 回の RPC で解決できるようにするため。

## 18. キーの一覧の field を 2 か所に書かせる

- **採らなかった案**: BatchGet 形の RPC では、親からの受け渡しの渡す先を省ける形。
- **理由**: 渡す先を BatchGet 形の RPC の宣言から補うことになり、「暗黙的な挙動を置かない」という原則に合わない。2 か所が違えば、エラーにできる。

## 19. 範囲を超えた 32-bit の整数は実行時のエラー

- 符号なしの 32-bit の整数（uint32、fixed32、uint32 の wrapper の型）は、JS 版の表のとおり `Int` に対応させる。値が `Int` の範囲を超えた場合は、その field を実行時のエラーにする。
- **採らなかった案**: 符号なしの 32-bit の整数の対応を変える形。JS 版の表と違う対応になる。

## 20. 結果が無い親には、null か空の list を返す

- BatchGet 形の RPC を型の field にしたとき、キーに合う結果が無い親には、単一の値の field なら null を、list の field なら空の list を返す。
- **理由**: JS 版のマージ済みの runtime と同じ振る舞いにするため。

## 21. 複数件を返す RPC では entity を解決できない

> **置き換え（2026-12-28）**: 48 と 49 で置き換わった。1 つのキーに複数件を返す RPC を使えないことは、BatchGet 形の lookup の規則として残る。

- **採らなかった案**: 1 つのキーに複数件を返す BatchGet 形の RPC でも、entity を解決できる形。複数件から 1 件を選ぶ規則が別に要る。
- **理由**: entity の解決は、1 つのキーに 1 つの entity を返す。2026-07 の JS 版の設計も、同じ定めにしていた。

## 22. BatchGet 形の field では、戻り値の取り出しを書けない

- **採らなかった案**: 未定のまま残す形。
- **理由**: 戻り値は、結果の一覧からキーで照合したものに決まる。response の別の field を取り出す余地が無いので、書かれていたらエラーにする。

## 23. BatchGet 形の list の field は、null を許さない

- 1 つのキーに複数件を返す BatchGet 形の RPC を型の field にしたとき、その field は list も要素も null を許さない型にする。単一の値の field は、結果が無い親に null を返すので、null を許す型になる。
- **採らなかった案**: list の field を、null を許す型にする形。RPC がエラーになっても、その field だけが null になり、親の object は残る。
- **理由**: この field は、結果が無い親にも空の list を返す。値の振る舞いと型を一致させる。2026-07 の JS 版の設計の例も、同じ指定にしていた。
- **引き受けたこと**: RPC がエラーになると、GraphQL の規則により、親の object が null になる。

## 24. 結果の一覧の null の指定は、型の field に関係させない

- BatchGet 形の RPC の結果の一覧の field に、null の可否の指定（`output_nullability`）が付いていても、型の field の null の可否は 23 の規則で決まる。
- **採らなかった案**: その指定があればコード生成のエラーにする形。同じ RPC を Query にも出して response の全体を返す使い方で、その指定を使えなくなる。
- **理由**: その指定は、response の message を型として出すときと、戻り値の取り出しでその field を返すときの、null の可否を決める（JS 版の規則）。型の field とは、指す対象が別である。

## 25. 入力の oneof を OneOf Input Object にする

- 入力の oneof は、GraphQL の OneOf Input Object（`@oneOf`）にする。形は、出力の union と対称にする。
  - message の中の oneof は、oneof の名前の field 1 つになる。型の名前は、union の名前に `Input` を付ける。
  - `squash_union` を付けた message は、message そのものが OneOf Input Object になる。oneof の名前の field は挟まない。
  - `squash_union` を付けた message を、oneof のコメント（`Input only`、`Output only`）が示す向きと逆の向きに使うか、使う向きに出るメンバーが 1 つも無ければ、コード生成のエラーにする。型そのものが oneof なので、message の中の oneof のように「field ごと出さない」という扱いができない。黙って中身の無い型を作らず、エラーにする。
  - message の中の oneof の field の null の可否と、入力に出すかどうかは、出力の union の field と同じに、oneof のコメントで決める。入力に出るメンバーが 1 つも無ければ、field も型も出さない。
  - メンバーに null を許さない指定があれば、コード生成のエラーにする。OneOf Input Object の field は null を許す型でなければならず、指定を黙って無視しないためである。
- **採らなかった案 A**: JS 版と同じく、oneof のメンバーを、通常の field として平らに出す形。
  - scalar のメンバーが、null を許さない型になる。scalar のメンバーが 2 つあると、どちらも必須なのに両方は渡せないので、呼べない field になる。
- **採らなかった案 B**: `squash_union` を付けた message でも、oneof の名前の field を 1 つ持つ、通常の入力の型にする形。
  - 出力では message が union そのものなのに、入力でだけ入れ子が 1 段増える。
- **理由**: 「ちょうど 1 つ」という oneof の制約を、スキーマで表せる。出力と入力の形もそろう。
- **引き受けたこと**: JS 版の今の形と違う。JS 版も、この形に追従させる。gateway の側にも、`@oneOf` を扱える版が要る。

## 26. Federation 2.0 を宣言する

> **置き換え（2026-12-28）**: 46 と 54 で置き換わった。`@link` の宣言は出さない。
>
> **追記（2026-12-29）**: `apollo2` の方式では、57 と 61 で、2.0 の `@link` の宣言をまた出すようにした。

- スキーマの先頭の `@link` で宣言するバージョンは、2.0 にする。
- **理由**: Federation の directive のうち使うのは `@key` と `@shareable` だけで、どちらも 2.0 にある。新しいバージョンを宣言する必要が無い。

## 27. 標準の scalar の書式を決める

- `Int64` は 10 進の文字列、`Byte` は padding のある標準の base64、`DateTime` は RFC 3339 の UTC で出す。
- **理由**: 64-bit の整数を JSON の数値で出すと、JavaScript の数値では精度が落ちる。`Byte` と `DateTime` は、広く使われる標準の書式に合わせる。
- 別の書式が要る利用者は、自分の変換を登録できる（12）。

## 28. plugin・runtime・生成物の名前を決める

- plugin は `protoc-gen-graphqlconnect`、runtime の package は `graphqlconnect`、生成物の package は `<proto の Go の package 名>graphqlconnect`、変数は `<Service の名前>Subgraph` にする。
- **理由**: connect-go の生成物（`<package 名>connect`）と、同じ付け方にそろえる。

## 29. 変換結果をバージョン付きの JSON にする

- 変換結果は JSON にして、生成された Go のファイルに文字列として埋め込む。
- **理由**: plugin と runtime は別々に更新されうる。変換結果が形式のバージョンを持てば、合わない組み合わせを mount のときに止められる。

## 30. 変換結果と server を mount のときに照合する

- runtime は、変換結果の message・field・型が、server に登録された descriptor と合うかを、mount のときに検査する。組み込みの scalar と proto の型の組も検査する。
- **理由**: 変換結果と、Go の message のコードは、別の plugin が生成する。片方だけが古いと、誤った field を読むおそれがある。リクエストが来る前に止める。

## 31. plugin が知らない引数はエラーにする

> **追記（2026-12-29）**: 受ける引数に、58 で `federation` が加わった。

- 受ける引数は、`scalar`・`shareable` と、標準の `paths`・`module`・`M` に限る。
- **理由**: 書き間違えた引数を黙って無視すると、意図と違うスキーマができる。「暗黙的な挙動を置かない」という原則に合わせる。

## 32. HTTP は POST の JSON だけを受ける

> **置き換え（2026-12-28）**: 理由のうち、スキーマを `_service { sdl }` で渡すという部分は、53 で置き換わった。スキーマは SDL のファイルで渡す。HTTP で受けるものは、変わらない。
>
> **追記（2026-12-29）**: `apollo2` の方式では、SDL のファイルと同じスキーマを、`_service { sdl }` でも読める（61）。

- GET、introspection、複数の操作をまとめたリクエストは扱わない。
- **理由**: subgraph を呼ぶのは Router であり、Router は POST の JSON で呼ぶ。スキーマは `_service { sdl }` で渡せる。

## 33. まとめて呼ぶ単位を、field の位置にする

> **追記（2026-12-28）**: 型の field と参照の規則は、変わらない。BatchGet 形の lookup をまとめる単位は、48 で決めた。

- 同じ階層の同じ field の位置にある親を、list の入れ子をまたいで集め、1 回の RPC にまとめる。違う位置の間では、まとめず、結果も使い回さない。
- **理由**: どの親をまとめるかが、クエリの形だけで決まる。呼ばれる RPC の数を、クエリから予測できる。

## 34. 応答とエラーを、実行の順に依らせない

- RPC は並行に呼ぶが、応答、エラーの件数と順序、呼ばれる RPC は、クエリとデータだけで決まるようにする。エラーは、応答での位置の順に並べる。null の伝播で null になった位置では、原因の最初の 1 件だけを報告する。
- **理由**: 同じリクエストの結果が実行のたびに変わると、テストと障害の調査が難しくなる。

## 35. RPC のエラーの見せ方を、Connect の HTTP に合わせる

> **追記（2026-12-28）**: runtime が Get 形の RPC で entity を取り出すときの `NOT_FOUND` は、48 で例外になった。Get 形の lookup の field と、Get 形の lookup の RPC で取る参照先の、2 つの場合である。
>
> **追記（2026-12-29）**: `apollo2` の `_entities` を、Get 形の lookup の RPC で解決するときの `NOT_FOUND` も、61 で例外に加わった。

- 自分で作った Connect のエラーだけ、code と文面を出す。上流の RPC のエラーと、Connect のエラーでないエラーの文面は出さない。エラーの details も載せない。
- **理由**: Connect で呼んだときに隠れる情報が、GraphQL を経由して出るのを防ぐ。RPC の実装は、GraphQL のためにエラーを書き分けなくてよい。

## 36. response のヘッダを、GraphQL の応答に載せない

- RPC の実装が書いた response のヘッダと trailer は、GraphQL の応答に載せない。
- **理由**: 1 つの GraphQL のリクエストが、複数の RPC を呼びうる。同じ名前のヘッダを、どう合わせるかが決まらない。

## 37. `float` は 32-bit の最短の表記で出す

- **JS 版との違い**: JS 版は、倍精度に広げた値を出す。`0.1` が `0.10000000149011612` になる。
- **理由**: 広げた桁は、元の値には無い情報である。32-bit の最短の表記でも、元の値に正確に戻せる。

## 38. entity の解決の誤りは、その位置だけに留める

> **置き換え（2026-12-28）**: 48 と 54 で置き換わった。`_entities` は無くなり、キーは lookup の引数で受け取る。存在しないキーを null にすることは、lookup でも変わらない。
>
> **追記（2026-12-29）**: `apollo2` の方式では、61 で `_entities` が戻った。誤りをその位置だけに留める規則も、同じである。

- 未知の型やキーの欠落があっても、その位置だけを null にして、エラーを付ける。ほかの位置は解決する。存在しないキーは、エラーにせず null にする。
- **理由**: Router は、多くのキーを 1 回のリクエストにまとめて送る。1 件の誤りで、ほかのキーの結果を失わせない。

## 39. 1 件を返す RPC の重複した結果は、エラーにする

> **置き換え（2026-12-28）**: 「entity の解決」は、48 の BatchGet 形の lookup に置き換わった。規則は変わらない。

- 1 つのキーに 1 件を返す BatchGet 形の RPC が、同じキーの結果を 2 件以上返したら、そのキーの位置をエラーにする。型の field でも、entity の解決でも同じである。
- **理由**: どれが正しいかを決める根拠が無い。最初の 1 件を使うと、RPC の誤りを隠すことになる。

## 40. 未設定のキーとゼロ値のキーの扱い

> **置き換え（2026-12-28）**: 規則は変わらない。参照先を取り出す手段は、48 で lookup の RPC に置き換わった。Get 形の RPC の `NOT_FOUND` も、参照先が無いものとして扱う。

- BatchGet 形の RPC を型の field にするとき、キーの値が未設定の親は、RPC に含めない。ゼロ値は、未設定と区別できないことがあるが、キーとして送る。
- 参照では、ゼロ値も未設定も「参照先が無い」とみなし、null を返す。
- **理由**: 参照の ID の field は、指す相手が無いときに空になる。型の field に渡すキーは、親が持つ値であり、ゼロ値が有効なキーである場合がある。

## 41. 繰り返しの参照は、要素の null を許さない

- 繰り返しの参照の field は、既定で、list は null を許し、要素は null を許さない型（例: `[User!]`）にする。
- **理由**:
  - 参照の field は、単一でも繰り返しでも、null を許さない指定（`output_nullability` の `NON_NULL`）が無ければ、null を許す。参照先が無い場合があるからである。
  - 要素が null を許さないのは、参照に限らない一般の規則である。list の要素は、常に null を許さない型にする。
- **引き受けたこと**: ゼロ値や、見つからない要素が 1 つでもあると、list の全体が null になる。

## 42. キーの型を、string と整数に限る

- entity のキー、参照の field、BatchGet 形の RPC のキーは、string か 32-bit・64-bit の整数に限る。
- **理由**: キーは、結果との照合に使う。値が等しいかどうかを、曖昧さ無しに決められる型に限る。

## 43. 名指しする field の条件を、request と response で分ける

- request の側で名指しする field は、GraphQL に出ていなくてよい。response の側で名指しする field は、出力に出ていなければならない。
- **理由**: request の側の field は、runtime が値を埋めるためのもので、GraphQL の利用者には見せない使い方が自然である。response の側の field は、GraphQL の戻り値になるので、ignore の指定と矛盾する。

## 44. すべてのオプションの扱いを決める

- `graphql/schema.proto` のすべてのオプションの field を、「変換に使う」「エラーにする」「何もしない」のどれかに決める。
- **理由**: 扱えないオプションを黙って無視すると、書いた人は、効いていないことに気付けない。
- `skip_resolver` は、手書きの resolver を前提にするので、「手書きの口を作らない」という原則に合わず、エラーにする。

## 45. 値を作れない入力の型は、コード生成のエラーにする

- 変換結果に入る入力の型のうち、有限の値を 1 つも作れないものがあれば、コード生成のエラーにする。エラーには、原因の message か oneof の、proto での名前を示す。
- 対象は OneOf Input Object に限らない。null を許さない field だけで循環する、通常の入力の型も含む。
- **理由**: 値を作れない型は、誰も呼べない引数や入力になる。GraphQL の仕様の 2026 年 9 月版では、値を作れない OneOf Input Object も、スキーマの誤りである（2025 年 9 月版では、この検査が抜けていた）。黙って出さず、原因の proto を示して止める。

## 46. GraphQL Federation 仕様を基準にする

> **追記（2026-12-29）**: 57 で変わった。Apollo Federation 2 の出力も、選べる方式の 1 つとして残す（採らなかった案 B）。1 つの SDL には 1 つの方式だけを出すので、2 つの方式が混ざることは無い。GraphQL Federation 仕様の方式を中立の標準とする考えは、変わらない。
>
> **追記（2026-12-29）**: 64 で位置づけが変わった。主の方式は Apollo Federation 2 で、GraphQL Federation 仕様の方式は、実験的な方式として残す。

- Federation の決まりは、GraphQL Foundation の [GraphQL Federation 仕様](https://graphql.github.io/graphql-federation-spec/draft/)（旧 Composite Schemas 仕様）に従う。
- **採らなかった案 A**: それまでの基準だった Apollo Federation 2 を続ける形。特定のベンダーの決まりである。
- **採らなかった案 B**: Apollo Federation 2 の出力も残し、両方に対応する形。1 つの SDL に 2 つの方式を混ぜることは、合成する道具が受け付けない。
- **理由**: 中立の標準に合わせる。subgraph が、専用の field（`_entities`、`_service`）を持たず、通常の GraphQL のスキーマと directive だけで成り立つ。
- **引き受けたこと**: 仕様は draft で、変わりうる。

## 47. entity の入口を、lookup の指定を付けた Query の field にする

> **追記（2026-12-29）**: lookup の宣言の形は、主の方式の `apollo2` でも同じである。`apollo2` では、宣言した RPC が、`_entities` で entity を解決する RPC にもなる（61）。

- `resolvers` の宣言に `federation: { lookup: true }` を付けると、その `Query` の field が entity の lookup になる。公開しないものには `internal: true` を付ける。
- **採らなかった案**: RPC の側に「この RPC が entity を解決する」と宣言する形（`(graphql.rpc).federation.entity_resolver`）。このオプションは削除した。
- **理由**: 仕様では、lookup は通常の field である。field の宣言に付けるのが、仕様と同じ形になる。

## 48. lookup に使える RPC を、Get 形と BatchGet 形の 2 つにする

- Get 形は、`batch` の無い RPC である。request の field が引数になり、lookup 1 回につき RPC を 1 回呼ぶ。RPC が `NOT_FOUND` を返したら、field は null になり、エラーは足さない。
- BatchGet 形は、`batch` のある RPC である。1 つの operation の root にある、同じ lookup の選択を、RPC 1 回にまとめる。結果の無いキーは null になる。
- **理由**:
  - Get 形は、仕様の lookup と 1 対 1 で対応し、多くの service が既に持っている。
  - BatchGet 形は、gateway が複数の lookup を 1 つの operation に alias でまとめて送ったときに、RPC を 1 回にできる。
  - `NOT_FOUND` を null にするのは、仕様の lookup が、entity が無いときに null を返すものだからである。

## 49. lookup の引数と戻り値の形を決める

- 親の型は `Query` に限る。戻り値は、その service の entity 1 件で、常に null を許す。引数はちょうど 1 つで、entity のキーの field と、名前、GraphQL の型、proto の型が一致する。
- entity 1 つにつき、lookup は 1 つまでにする。キーを持つ message を返す service には、その lookup が要る。
- **仕様との関係**: 仕様の検証では、list を返す lookup と、引数の無い lookup はエラーになり、null を許さない型を返す lookup は警告になる。

## 50. field を足す型には、lookup を自動で足す

> **追記（2026-12-29）**: `apollo2` の方式では、自動の lookup を出さない。field を足した型には、`_entities` で入る（61）。名前の衝突の検査は、方式によらず行う（60）。

- 他の subgraph の型に field を足すと、`userById(id: ID!): User @lookup @internal` の形の field を、`Query` に自動で足す。RPC は呼ばず、引数のキーだけを持つ object を返す。引数の値は、キーを運ぶ proto の field の型で、scalar の変換を通す。
- 参照するだけの型には、lookup を足さない。
- **理由**: 仕様では、field を足す側の subgraph にも、その型に入るための lookup が要る。この lookup は、field を足す宣言から一意に決まり、`@internal` なので、合成後のスキーマに出ない。

## 51. 他の subgraph の型のキーは、proto の型もそろえる

- 同じ「他の subgraph の型」のキーを運ぶ field（受け渡しの渡す先の field と、参照の field）は、proto の型が一致していなければ、コード生成のエラーにする。
- **理由**: 自動の lookup が受け付けるキーの範囲を、どの field を基準にしても同じにするため。

## 52. Query の field が無い service は、コード生成のエラーにする

> **追記（2026-12-29）**: 60 で、理由が加わった。`apollo2` の方式だけなら、runtime が `Query` に `_service` を足すので、`Query` の field が無い service も通せる。方式によらず同じ結果にするため、同じエラーにする。

- `resolvers` を 1 つ以上持つのに、`Query` の field が 1 つも無い service は、エラーにする。`resolvers` を 1 つも持たない service は、何も生成せず、エラーにもしない。
- **理由**: GraphQL のスキーマには、`Query` の型が要る。切り替えの前は、runtime が `Query` に `_service` を足していたので、宣言に `Query` の field が無くてもスキーマになった。

## 53. SDL を、plugin がファイルで出す

> **追記（2026-12-29）**: ファイルの名前、場所、directive の定義を含めないことは、方式によらない。中身は、61 で方式によって変わるようになった。SDL を取り出す決まりが無いという理由は、GraphQL Federation 仕様の方式のものである。`apollo2` の方式では、`_service { sdl }` でも取り出せる。

- plugin は、service ごとに `<service の完全修飾名>.graphql` を、Go の生成物と同じディレクトリに出す。directive の定義は、仕様の例と同じく、含めない。合成の道具が文書の中に定義を求める場合は、合成を行う側（gateway を組む側）が、ファイルのコピーに定義を足す。ツールの責務はファイルを出すところまでなので、ツールは定義を足さない。生成されたファイルは、生成し直すと上書きされるので、書き換えない。出力を止める引数と、場所を変える引数は置かない。
- 7 のうち、「スキーマのファイル出力をツールは持たない」という部分を変える。ファイルをレジストリに送ること、合成、検査は、引き続き扱わない。
- **理由**: 仕様には、subgraph から SDL を取り出す決まりが無い。SDL はコード生成の時点で確定するので、server を起動せずに合成に渡せる。

## 54. runtime から、Apollo Federation の専用の field と型を無くす

> **追記（2026-12-29）**: 57 と 61 で変わった。削除したままなのは、`graphql` の方式である。`apollo2` の方式では、runtime が専用の field と型を足し、SDL に `@link` を書く。変換結果の形式のバージョンは、62 で 3 に上げた。

- `_service`、`_entities`、`_Any`、`_Entity`、`_Service` を削除した。SDL の `@link` の宣言も外した。変換結果の形式のバージョンは 2 に上げた。
- **理由**: 46 のとおり、subgraph を、通常の GraphQL のスキーマと directive だけで成り立つものにするため。

## 55. lookup の切り替えに合わせて、入れないものを決める

> **追記（2026-12-29）**: `apollo2` の方式で、Apollo Federation の directive のうち使うのは、`@link`、`@key`、`@shareable` だけである（61）。

- variable batching は入れない。**理由**: GraphQL over HTTP の提案が、まだマージされていない。
- `@is`、`@require`、`@provides`、`@external`、`@override`、`@inaccessible`、`@interfaceObject` は扱わない。
- 複合キーと、1 つの entity に複数のキーを持たせる形は扱わない。

## 56. 出力のパスの重なりを、コード生成のエラーにする

- plugin は、ファイルを書き出す前に、1 回の実行で出す Go のファイルと SDL のファイルのパスを検査する。同じパスが 2 つ以上あれば、エラーにして、ファイルを 1 つも出さない。
- パスは、どの環境でも、大文字と小文字を区別せずに比べる。大文字と小文字だけが違うパスも、エラーにする。
- エラーは、衝突した組み合わせに効く直し方だけを案内する。Go のファイルどうしなら、proto のファイルの名前か `go_package`。同じ proto のファイルの SDL どうしなら、service の名前。別々の proto のファイルの SDL どうしなら、service の名前か、片方の `go_package` である。
- **理由**: 黙って上書きしないため。大文字と小文字を区別しないファイルシステムでは、大文字と小文字だけが違うパスも同じファイルになり、片方が黙って上書きされる。

## 57. 出力の方式を 2 つにする

> **追記（2026-12-29）**: 64 で位置づけが変わった。2 つの方式は対等ではなく、`apollo2` が主の方式で、`graphql` は実験的な方式である。

- GraphQL Federation 仕様の方式と、Apollo Federation 2 の subgraph の決まりの方式の、2 つを出せるようにする。
- **採らなかった案**: GraphQL Federation 仕様の方式だけを出す形（46）。
- **理由**:
  - 広く使われている gateway の部品には、Apollo Federation の subgraph の決まりしか扱わないものがある（本文の付録 B）。仕様の方式だけを出す subgraph は、それらにぶら下がらない。
  - 仕様の方式を残すのは、中立の標準に合わせるという方針を保つためである。gateway の側が仕様に対応したときに、proto を変えずに切り替えられる。

## 58. 方式は、plugin の引数で指定する

> **追記（2026-12-29）**: 選べる値のうち、`graphql` は実験的である（64）。

- `federation=graphql` か `federation=apollo2` を指定する。
- **採らなかった案**: proto のオプションで指定する形。同じ proto を、別の gateway に向けて使えなくなる。
- **理由**: 方式は、スキーマの内容ではなく、どの gateway にぶら下げるかで決まる。

## 59. 方式の指定を必須にし、既定を置かない

> **追記（2026-12-29）**: 66 で、理由が加わった。選べる値が 1 つだけの時点から必須にする。エラーの案内は、`apollo2` を先に挙げ、`graphql` には実験的だと書く。

- 指定が無ければ、選べる値を案内する、コード生成のエラーにする。
- **採らなかった案**: どちらかの方式を既定にする形。その方式を扱わない gateway に渡したときに、合成の段階で初めてエラーになる。
- **理由**: 「暗黙的な挙動を置かない」という原則に合わせる。設定を読めば、方式が分かる。

## 60. proto のオプションと検査を、方式によらず同じにする

> **追記（2026-12-29）**: 67 で、範囲が定まった。`apollo2` だけを選べる時点から、両方の方式を前提にした検査をする。

- 同じ proto は、どちらの方式でも同じ結果になる。通るか、同じエラーになるかのどちらかである。
- Apollo の方式だけなら通せる proto（例: `Query` の field が無い service）も、同じエラーにする。
- **理由**: 方式を切り替えたときに、proto を直す必要が出ないようにするため。

## 61. 方式で変えるのは、SDL の形と、runtime の専用の field だけにする

- `apollo2` の SDL は、先頭に 2.0 の `@link` の宣言を書く。宣言した lookup は、directive の無い `Query` の field になる。`internal` の lookup と自動の lookup は、`Query` に出さない。参照するだけの型の `@key` には、`resolvable: false` を付ける。
- `apollo2` の runtime は、`_service { sdl }` と `_entities`、そのための型（`_Any`、`_Entity`、`_Service`）を足す。
- `_entities` は、lookup に宣言した RPC で解決する。BatchGet 形は、型ごとにまとめて呼ぶ。Get 形は、キー 1 つにつき 1 回呼び、`NOT_FOUND` は null にする。field を足している他の subgraph の型は、キーだけの object を返す。

## 62. 方式を変換結果に載せ、runtime はそれに従う

- runtime の側の option では、方式を選ばせない。1 つの subgraph が出す方式は 1 つである。変換結果の形式のバージョンは 3 に上げた。
- **採らなかった案**: runtime の option で方式を選ぶ形。
- **理由**: plugin が出す SDL のファイルと、runtime が出すスキーマを、必ず同じ方式にするため。

## 63. runtime が使う名前は、どちらの方式でも使えないようにする

> **追記（2026-12-29）**: `graphql` の方式が自動で足す lookup の名前（`<型名>By<キー名>`）も、同じ理由で、両方の方式で使えない（67）。

- 型の名前 `_Any`、`_Entity`、`_Service`、`federation__FieldSet`、`link__Import`、`link__Purpose` と、`Query` の field の名前 `_service`、`_entities` を予約する。`FieldSelectionSet` と `FieldSelectionMap` の予約は、これまでどおりである。
- 型の名前として使えない名前（`Query`、`Mutation`、`Subscription` と、上の型の名前）は、`scalar=` で対応づける先にも使えない。ただし、組み込みの scalar には、対応づけられる。
- 型の名前の検査は、その subgraph の SDL に実際に出る名前だけを対象にする。入力だけに使う message `Query` は、`QueryInput` になるので通る。
- `scalar=` の引数の検査は、変換の前に、引数の値だけを見て行う。そのため、対応づけた scalar を subgraph が使わない場合でも、エラーになる。
- **理由**:
  - どちらの方式でも予約するのは、60 と同じく、方式によらず同じ結果にするためである。
  - `scalar=` で対応づける先の名前は、SDL に scalar として出る。root の型、仕様の scalar、runtime が使う型と同じ名前になると、生成は通っても、mount か合成で失敗する。誤りを、コード生成の時点で分かるようにする。

## 64. GraphQL Federation 仕様の方式を、実験的な方式と位置づける

- 主の方式は、Apollo Federation 2 の方式（`apollo2`）にする。GraphQL Federation 仕様の方式（`graphql`）は、実験的な方式にする。`graphql` の出力と振る舞いは、仕様の変更に合わせて、予告なく変わりうる。
- **理由**:
  - 仕様は draft（repo の README は Stage 0）で、`@lookup`、`@require`、`@internal` の規則を変える提案が続いている。gateway と subgraph の間の通信も、仕様に書かれていない。
  - Apollo Federation 2 の決まりは、広く使われている gateway の部品が扱う。

## 65. 仕様の方式を、ほかの部分から切り離す

- GraphQL Federation 仕様の方式は、独立した変更として足せるようにし、ほかの部分は、それが無くても成り立つようにする。設計の文書でも、この方式の説明は 1 つの節と付録にまとめる。
- **理由**: 仕様の方式を入れる・入れないを、ほかの部分と切り離して決められるようにするため。

## 66. 方式の引数は、選べる値が 1 つの時点から必須にする

- `federation` に選べる値が `apollo2` だけのときも、指定を必須にする。
- **理由**: 後で方式を足しても、既存の設定の意味が変わらないようにするため。設定を読めば、どの方式で出しているかが、常に分かる。

## 67. 検査は、最初から両方の方式を前提にする

- `apollo2` だけを選べる時点から、変換の検査とエラーを、両方の方式を前提にしたものにする。例えば、resolver を持つ service には `Query` の field が要る。field を足した他の subgraph の型ごとに、`<型名>By<キー名>` の名前は使えない。予約した名前も、両方の方式の分を使えない。
- **理由**: 後で `graphql` の方式を足したときに、それまで通っていた proto が、エラーにならないようにするため。
