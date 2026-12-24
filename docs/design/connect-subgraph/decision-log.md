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
| 16 | 無い型を親にする宣言では、受け渡しを必須にする | 4 |
| 17 | 複数件を返す BatchGet 形の RPC を型の field に使える | 4 |
| 18 | キーの一覧の field を 2 か所に書かせる | 4 |
| 19 | 範囲を超えた 32-bit の整数は実行時のエラー | 6 |
| 20 | 結果が無い親には、null か空の list を返す | 4 |
| 21 | 複数件を返す RPC では entity を解決できない | 5 |
| 22 | BatchGet 形の field では、戻り値の取り出しを書けない | 4 |
| 23 | BatchGet 形の list の field は、null を許さない | 4 |
| 24 | 結果の一覧の null の指定は、型の field に関係させない | 4 |
| 25 | 入力の oneof を OneOf Input Object にする | 6 |
| 26 | Federation 2.0 を宣言する | 3 |
| 27 | 標準の scalar の書式を決める | 6 |
| 28 | plugin・runtime・生成物の名前を決める | 3 |
| 29 | 変換結果をバージョン付きの JSON にする | 3 |
| 30 | 変換結果と server を mount のときに照合する | 7 |
| 31 | plugin が知らない引数はエラーにする | 8 |
| 32 | HTTP は POST の JSON だけを受ける | 3 |
| 33 | まとめて呼ぶ単位を、field の位置にする | 3 |
| 34 | 応答とエラーを、実行の順に依らせない | 3 |
| 35 | RPC のエラーの見せ方を、Connect の HTTP に合わせる | 3 |
| 36 | response のヘッダを、GraphQL の応答に載せない | 3 |
| 37 | `float` は 32-bit の最短の表記で出す | 6 |
| 38 | entity の解決の誤りは、その位置だけに留める | 5 |
| 39 | 1 件を返す RPC の重複した結果は、エラーにする | 4、5 |
| 40 | 未設定のキーとゼロ値のキーの扱い | 4、5 |
| 41 | 繰り返しの参照は、要素の null を許さない | 5 |
| 42 | キーの型を、string と整数に限る | 5 |
| 43 | 名指しする field の条件を、request と response で分ける | 4、8 |
| 44 | すべてのオプションの扱いを決める | 8 |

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

- スキーマの先頭の `@link` で宣言するバージョンは、2.0 にする。
- **理由**: 使う directive は `@key` と `@shareable` だけで、どちらも 2.0 にある。新しいバージョンを宣言する必要が無い。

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

- 受ける引数は、`scalar`・`shareable` と、標準の `paths`・`module`・`M` に限る。
- **理由**: 書き間違えた引数を黙って無視すると、意図と違うスキーマができる。「暗黙的な挙動を置かない」という原則に合わせる。

## 32. HTTP は POST の JSON だけを受ける

- GET、introspection、複数の操作をまとめたリクエストは扱わない。
- **理由**: subgraph を呼ぶのは Router であり、Router は POST の JSON で呼ぶ。スキーマは `_service { sdl }` で渡せる。

## 33. まとめて呼ぶ単位を、field の位置にする

- 同じ階層の同じ field の位置にある親を、list の入れ子をまたいで集め、1 回の RPC にまとめる。違う位置の間では、まとめず、結果も使い回さない。
- **理由**: どの親をまとめるかが、クエリの形だけで決まる。呼ばれる RPC の数を、クエリから予測できる。

## 34. 応答とエラーを、実行の順に依らせない

- RPC は並行に呼ぶが、応答、エラーの件数と順序、呼ばれる RPC は、クエリとデータだけで決まるようにする。エラーは、応答での位置の順に並べる。null の伝播で null になった位置では、原因の最初の 1 件だけを報告する。
- **理由**: 同じリクエストの結果が実行のたびに変わると、テストと障害の調査が難しくなる。

## 35. RPC のエラーの見せ方を、Connect の HTTP に合わせる

- 自分で作った Connect のエラーだけ、code と文面を出す。上流の RPC のエラーと、Connect のエラーでないエラーの文面は出さない。エラーの details も載せない。
- **理由**: Connect で呼んだときに隠れる情報が、GraphQL を経由して出るのを防ぐ。RPC の実装は、GraphQL のためにエラーを書き分けなくてよい。

## 36. response のヘッダを、GraphQL の応答に載せない

- RPC の実装が書いた response のヘッダと trailer は、GraphQL の応答に載せない。
- **理由**: 1 つの GraphQL のリクエストが、複数の RPC を呼びうる。同じ名前のヘッダを、どう合わせるかが決まらない。

## 37. `float` は 32-bit の最短の表記で出す

- **JS 版との違い**: JS 版は、倍精度に広げた値を出す。`0.1` が `0.10000000149011612` になる。
- **理由**: 広げた桁は、元の値には無い情報である。32-bit の最短の表記でも、元の値に正確に戻せる。

## 38. entity の解決の誤りは、その位置だけに留める

- 未知の型やキーの欠落があっても、その位置だけを null にして、エラーを付ける。ほかの位置は解決する。存在しないキーは、エラーにせず null にする。
- **理由**: Router は、多くのキーを 1 回のリクエストにまとめて送る。1 件の誤りで、ほかのキーの結果を失わせない。

## 39. 1 件を返す RPC の重複した結果は、エラーにする

- 1 つのキーに 1 件を返す BatchGet 形の RPC が、同じキーの結果を 2 件以上返したら、そのキーの位置をエラーにする。型の field でも、entity の解決でも同じである。
- **理由**: どれが正しいかを決める根拠が無い。最初の 1 件を使うと、RPC の誤りを隠すことになる。

## 40. 未設定のキーとゼロ値のキーの扱い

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
