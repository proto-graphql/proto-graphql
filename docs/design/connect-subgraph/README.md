# connect-go の service を、手書きなしで Federation の subgraph にする設計

## この文書について

- **読み手**: protobuf・Connect・GraphQL の Federation を使うエンジニアで、この件をまだ知らない人。
- **問い**: connect-go v2 の service を、GraphQL の実装を手で書かずに Federation の subgraph にするには、proto に何を書き、ツールはどう動くのか。
- **結論**: proto にアノテーションを書いてコード生成を回し、Go の server に 1 行足すと、proto の service 1 つが 1 つの subgraph になり、RPC の実装と interceptor はそのまま使われる。subgraph を合成に渡すための SDL のファイルも、同じコード生成で出る。
- **頼みたいこと**: オプションの形と規則に異論があれば、この文書の PR にコメントしてほしい。
- **subgraph の方式**: 出す subgraph は、Apollo Federation 2 の subgraph の決まりに従う（[2 章](#出力の方式はplugin-の引数で指定する)）。ほかに、draft の GraphQL Federation 仕様に従う、実験的な方式も選べる。実験的な方式の説明は、[5 章](#実験的な方式-graphql-federation-仕様) にまとめる。
- **前提**: 対象は connect-go v2 で、connect-go v1 では動かない。着地済みの experimental な RPC 用オプションの一部を置き換える。オプションの変更と Go 版の実装は、この文書とは別の PR にある。

採らなかった案とその理由は、[判断の経緯](./decision-log.md) に分けてある。インストールや設定の手順は、この文書では扱わない。使い方の文書は、Go の module の README にある。

## 1. 使う側は、proto に書いて、生成して、mount するだけになる

サービスのチームがすることは 3 つである。

**1. proto の RPC にアノテーションを書く。**

```proto
service ReviewService {
  rpc GetReview(GetReviewRequest) returns (GetReviewResponse) {
    option (graphql.rpc) = {
      resolvers: [{
        parent: "Query"
        field: "review"
        response_field: "review"
        federation: { lookup: true }
      }]
    };
  }
}
```

**2. `buf generate` を回す。** Go 製の plugin が、service ごとに、subgraph の内容を埋め込んだ Go のファイルと、subgraph のスキーマを書いた SDL のファイル（`.graphql`）を出す。plugin の引数 `federation` で、subgraph の方式を必ず指定する。この文書では、主の方式である `federation=apollo2`（Apollo Federation 2）を使う（[2 章](#出力の方式はplugin-の引数で指定する)）。

**3. Go の server に、mount の 1 行を足す。** mount は、HTTP の path に、GraphQL を受ける handler を登録することを指す。

```go
err := graphqlconnect.Mount(mux, "/graphql/reviews", server,
    reviewsv1graphqlconnect.ReviewServiceSubgraph)
```

これで、次の field を持つ subgraph が、同じ Go のプロセスの中で動く。

```graphql
type Query {
  review(id: ID!): Review
}
```

proto の `lookup: true` は、「この RPC を使えば、`Review` をキーから取り出せる」という宣言である。gateway が、ほかの subgraph から `Review` をたどるときは、runtime がこの RPC で `Review` を取り出す（[5 章](#5-entity-はキーと-lookup-で宣言する)）。SDL のファイルは、subgraph を合成する道具に渡す。

全体は、ビルド時と実行時の 2 つに分かれる。

```mermaid
flowchart LR
  subgraph build["ビルド時"]
    direction LR
    proto["proto と<br/>アノテーション"] --> plugin["Go 製の plugin"]
    plugin --> ir["変換結果<br/>（Go に埋め込み）"]
    plugin --> sdl["SDL の<br/>ファイル"]
  end
  router["Router"]
  subgraph run["実行時（1 プロセス）"]
    direction LR
    ep["subgraph の<br/>endpoint"] --> rt["runtime"]
    rt -->|"RPC を呼ぶ"| srv["Connect server"]
    srv --> ic["interceptor"]
    ic --> impl["RPC の実装"]
  end
  router -->|"GraphQL"| ep
  ir -.->|"読み込む"| rt
  sdl -.->|"合成を経て渡る"| router
```

*図 1: 全体像。runtime は、変換結果を読んで GraphQL のリクエストを実行する Go のライブラリである。plugin がビルド時に作った変換結果を、runtime が mount のとき（起動時）に読み込む。SDL のファイルは、gateway を組む側がほかの subgraph のものと合成し、Router に渡す。実行時の箱は、Go のプロセス 1 つである。*

この設計の要点は 4 つである。

- GraphQL 用のコード（resolver、型の変換、まとめて取得するための仕組み）を、誰も手で書かない。
- RPC の実装と interceptor は、Connect で呼ばれたときと同じに動く。
- proto の service 1 つが、1 つの subgraph になる。
- 誤りは、ほぼすべてコード生成の時点で分かる。

## 2. ツールが受け持つのは、subgraph と SDL のファイルを作るところまで

### 達成したいこと

各サービスのチームが、proto と connect-go v2 の server だけを持てば、その server が Federation の subgraph になる。スキーマの更新のためにサービスの側ですることは、proto の変更、コード生成、そのサービスのデプロイだけである。

背景は、サービスが多数あるマイクロサービスの環境である。Go の Connect server を呼ぶ GraphQL の resolver を、サービスごとに手で書くことを無くしたい。

### 責務の境界

このツールの責務は、proto から、選んだ方式の決まりに合った subgraph を作り、そのスキーマを SDL のファイルに出すところまでである。

gateway は、複数の subgraph を 1 つの GraphQL の API にまとめる側を指す。Router と、スキーマのレジストリを含む。SDL のファイルをレジストリに送ること、composition（複数の subgraph のスキーマを 1 つに合成すること）、合成の結果の検査は、gateway を組む側の話であり、このツールは扱わない。

```mermaid
flowchart LR
  subgraph tool["このツールの範囲"]
    direction LR
    a["proto"] --> s["SDL の<br/>ファイル"]
    a --> b["subgraph<br/>（選んだ方式）"]
  end
  subgraph gw["gateway を組む側の範囲"]
    direction LR
    c["スキーマの登録"] --> d["composition"]
    d --> e["Router"]
  end
  s -.->|"渡す"| c
  e -.->|"GraphQL"| b
```

*図 2: 責務の境界。ツールは、subgraph と、そのスキーマの SDL のファイルを作るところまでを受け持つ。ファイルを集めて登録し、合成するのは、gateway を組む側である。*

### 出力の方式は、plugin の引数で指定する

subgraph の方式は、plugin の引数 `federation` で指定する。どの方式にするかは、スキーマの内容ではなく、subgraph をどの gateway にぶら下げるかで決まる。

| 引数 | 出す subgraph | 位置づけ |
|---|---|---|
| `federation=apollo2` | Apollo Federation 2 の subgraph | 主の方式 |
| `federation=graphql` | GraphQL Federation 仕様の subgraph | 実験的 |

主の方式を Apollo Federation 2 にするのは、広く使われている gateway の部品が、この決まりを扱うからである（[付録 B](#付録-b-確かめた事実)）。この文書は、断りの無い限り、`apollo2` の方式を説明する。`graphql` は、draft の仕様に従う実験的な方式で、出力と振る舞いが予告なく変わりうる（[5 章](#実験的な方式-graphql-federation-仕様)）。

方式の指定は必須で、既定は無い。指定が無ければ、選べる値を案内するエラーになる。設定を読めば、どの方式で出しているかが、常に分かる。後で方式を足しても、既存の設定の意味は変わらない。

proto のオプションと、変換の検査とエラーは、方式によらず同じである。方式を切り替えるときに、proto を直す必要は無い。

### SDL に出る directive

SDL のファイルに出る directive は、次の 5 つで全部である。

| directive | 意味 |
|---|---|
| `@link` | Federation 2.0 の決まりを使うことを宣言する |
| `@key` | entity のキーを示す |
| `@shareable` | 複数の subgraph が定義できる型を示す |
| `@oneOf` | 入力の oneof を示す（[6 章](#oneof-は出力では-union入力では-oneof-input-object-にする)） |
| `@deprecated` | proto の `deprecated` の指定を示す |

前の 3 つは Federation の directive で、後の 2 つは GraphQL の仕様に組み込みの directive である。

### 設計の原則

- **手書きの口を作らない。** GraphQL での見え方は、proto の定義とアノテーションだけで決まる。アノテーションで表せない field は、RPC を足してアノテーションで表す。
- **暗黙的な挙動を置かない。** 宣言が足りないときに、名前やほかの宣言から補うことはせず、エラーにする。省略できる項目とその既定値は、[8 章](#8-オプションの一覧) に書いたものに限る。
- **方式を変えても、proto は変えない。** proto のオプション、検査、エラーは、方式によらず同じにする。片方の方式でだけ通る proto は、もう片方でも同じエラーにする。
- **変換の規則は JS 版に合わせる。** JS 版は [proto-graphql-js](https://github.com/proto-graphql/proto-graphql-js) を指す。JS 版と違う点は、[6 章](#6-型の変換は-js-版の規則に合わせる) に挙げるものに限る。同じ proto から Go 版と JS 版が同じ結果を出すことを確かめるテストの期待値は、仕様としてこの repo に置く。
- **subgraph は Go の server と同じプロセスに置く。** 別のプロセスを足さない。

### service 1 つが subgraph 1 つ

subgraph の単位は、proto の service 定義 1 つである。1 つの server に service が 2 つ登録されていれば、subgraph も GraphQL の endpoint も 2 つになる。別の service が持つ entity は、同じ server にあっても、別の subgraph のものとして扱う。

```mermaid
flowchart LR
  router["Router"]
  subgraph proc["Go の server"]
    direction TB
    ep1["endpoint A"] -->|"RPC"| s1["service A"]
    ep2["endpoint B"] -->|"RPC"| s2["service B"]
  end
  router --> ep1
  router --> ep2
```

*図 3: service と subgraph の対応。1 つのプロセスの中に、service ごとの endpoint ができる。endpoint は runtime が受け、その service の RPC を呼ぶ。*

この単位にすると、subgraph の範囲が、service のファイルとそれが import するファイルで閉じる。plugin は、proto から決まる型と field のすべてを、ビルド時に組み立てられる。

## 3. ビルド時に変換結果を作り、実行時にそれを解釈する

### ビルド時: plugin が変換結果を Go に埋め込み、SDL のファイルを出す

`buf generate` に、Go 製の protoc plugin を 1 つ足す。plugin は、service 1 つ分の subgraph の「変換結果」を計算し、Go のファイルに埋め込む。変換結果はデータであり、resolver のコードではない。変換ルールは Go で実装する。変換結果が持つ情報と、Go の descriptor が持つ情報は、次のように分かれる。

| 情報 | 持つ場所 |
|---|---|
| GraphQL の型名、field 名 | 変換結果 |
| nullability、description | 変換結果 |
| field と RPC の対応 | 変換結果 |
| subgraph の方式 | 変換結果 |
| proto の field の型と番号 | Go の descriptor |
| oneof の構成 | Go の descriptor |

変換結果に載せるのは、コメントとルールを解決した結果だけである。proto の構造は、runtime が Go に登録された descriptor から読む。

変換結果の形式は JSON で、生成された Go のファイルに文字列として埋め込む。変換結果は形式のバージョンを持ち、runtime は mount のときに、自分が扱えるバージョンかを照合する。引数で指定した方式も、変換結果に入る。runtime は、変換結果に書かれた方式に従う。runtime の側に、方式を選ぶ option は無い。

plugin と runtime、生成物の名前は次のとおり。

| 対象 | 名前 |
|---|---|
| plugin | `protoc-gen-graphqlconnect` |
| runtime の package | `graphqlconnect` |
| 生成物の package | `<proto の Go の package 名>graphqlconnect` |
| 生成物の変数 | `<Service の名前>Subgraph` |
| SDL のファイル | `<service の完全修飾名>.graphql` |

plugin が変数と SDL のファイルを出すのは、GraphQL の宣言がある service だけである。1 回の実行で出す方式は 1 つで、対象のすべての service に効く。変換の誤りが複数あれば、plugin は、対象のすべての service の分をまとめて報告する。

ビルド時の手順が要る理由は、変換ルールが proto のコメントを使うからである。コメントは、nullability、入力と出力の出し分け、GraphQL の description を決める。一方、Go のコード生成は、Go に埋め込む descriptor からコメントを落とす。実行時に descriptor を読むだけでは、変換ルールを再現できない。

plugin が、import したファイルにある型まで組み立てられる理由は、protoc が、import したファイルのコメントも plugin に渡すからである。

SDL のファイルは、変換結果と同じ内容から作り、生成された Go のファイルと同じディレクトリに置く。中身は、生成元の proto、service の名前、方式を書いたコメントと、subgraph のスキーマである。

- **使い方**: subgraph を合成する道具に渡す。スキーマはコード生成の時点で確定するので、server を起動せずに取り出せる。動いている server からは、同じスキーマを `_service { sdl }` で読める（[5 章](#gateway-は_entities-で-entity-に入る)）。
- **directive の定義は含めない**: Federation の directive を、定義なしで使う。定義は、合成する道具が持つ。
- **変えられない点**: 出力を止める引数と、場所を変える引数は無い。

plugin は、ファイルを書き出す前に、1 回の実行で出す Go のファイルと SDL のファイルのパスを、すべて比べる。同じパスが 2 つ以上あれば、エラーにして、ファイルを 1 つも出さない。片方が、もう片方を黙って上書きするのを防ぐためである。

パスは、どの環境でも、大文字と小文字を区別せずに比べる。大文字と小文字を区別しないファイルシステムでは、大文字と小文字だけが違うパスが、同じファイルになるからである。エラーになるのは、例えば次の場合である。

- 同じ `go_package` の 2 つの proto のファイルが、同じファイル名を持つ（`paths` の既定の `import` の場合）。Go のファイルが、同じパスになる。
- 同じ proto の package に、`service FooBar` と `service Foobar` がある。SDL のファイルのパスが、大文字と小文字だけの違いになる。

エラーは、衝突した組み合わせに効く直し方を案内する。

| 衝突したもの | 直し方の案内 |
|---|---|
| Go のファイルどうし | proto のファイルの名前か、`go_package` を変える |
| 同じ proto のファイルの SDL どうし | service の名前を変える |
| 別々の proto のファイルの SDL どうし | service の名前か、片方の `go_package` を変える |

GraphQL のスキーマには、`Query` の型が要る。GraphQL の宣言があるのに、`Query` の field が 1 つも無い service は、コード生成のエラーになる。`internal` の lookup と、field を足した他の subgraph の型（[5 章](#他の-subgraph-の型は型名とキーで指す)）は、SDL の `Query` には出ないが、この検査では `Query` の field に数える。それだけを持つ service はエラーにならず、SDL には `Query` の型が出ない。それでも成り立つのは、runtime が `Query` に `_service` を足すので、runtime のスキーマには `Query` の型があるからである。SDL のファイルと `_service { sdl }` には、runtime が足す定義を含めないので、`Query` の型は現れない。

`Query` の field が 1 つも無い service も、`apollo2` の runtime のスキーマは成り立つが、エラーにする。どちらの方式でも、同じ proto を同じ結果にするためである。

### 実行時: runtime が RPC を Connect の server 経由で呼ぶ

Go の runtime ライブラリを、service ごとに、path を明示して mount する。runtime は変換結果から GraphQL のスキーマを組み、リクエストを実行する。Federation の決まりが求める専用の field（`_service`、`_entities`）は、変換結果には入れず、runtime が足す（[5 章](#gateway-は_entities-で-entity-に入る)）。

```mermaid
sequenceDiagram
  participant R as Router
  participant G as runtime
  participant S as Connect server
  participant I as interceptor
  participant H as RPC の実装
  R->>G: GraphQL のクエリ
  G->>G: 構文・型・変数の検査
  G->>S: RPC を呼ぶ
  S->>I: 登録済みの順に通す
  I->>H: request
  H-->>I: response
  I-->>S: response
  S-->>G: response
  G->>G: field を読む
  G-->>R: GraphQL の結果
```

*図 4: リクエストの流れ。runtime は、クエリの構文と型、変数の値を検査してから RPC を呼ぶ。RPC は Connect の server を通るので、server に登録した interceptor（server の全体で共通）がそのまま動く。*

- **RPC の呼び方**: runtime は、Connect の server が持つ「手続きを名前で呼ぶ」入口を使う。登録済みの interceptor と RPC の実装が、Connect で呼ばれたときと同じに動く。同じ構造の先行例は、REST を Connect の server に足す Connect 公式のライブラリ（vanguard v2）である。
- **ヘッダ**: GraphQL の HTTP リクエストのヘッダは、RPC の呼び出しのリクエストヘッダとして interceptor に渡す。認証の interceptor が、そのまま働く。interceptor からは、protocol が `graphql` の呼び出しとして見える。RPC の実装が書いた response のヘッダと trailer は、GraphQL の応答に載せない。1 つの GraphQL のリクエストが、複数の RPC を呼びうるからである。
- **GraphQL の実行**: parser と validator は既存のライブラリ（gqlparser）を使い、executor は専用に作る。resolver はすべて機械的で、RPC を呼ぶか、proto の message から field を読むかのどちらかだからである。
- **まとめて呼ぶ**: executor を自分で持つので、同じ階層の親をまとめて、1 回の BatchGet 形の RPC で解決できる。BatchGet 形の RPC は、キーの一覧を受け取り、該当するものの一覧を返す RPC を指す。まとめて取得するための別の仕組み（DataLoader など）は要らない。
- **custom scalar の値**: 値の変換は、mount のときに scalar ごとに明示的に登録する。runtime は標準の変換を同梱する（[6 章](#6-型の変換は-js-版の規則に合わせる)）。

Go での使い方は次のとおり。

```go
server := connect.NewServer(interceptors...)
reviewsv1connect.RegisterReviewServiceHandler(server, impl)
connecthttp.Mount(mux, server) // Connect / gRPC / gRPC-Web

// 生成された subgraph の定義を、path を明示して mount する
err := graphqlconnect.Mount(mux, "/graphql/reviews", server,
    reviewsv1graphqlconnect.ReviewServiceSubgraph,
    graphqlconnect.WithScalar("DateTime", graphqlconnect.DateTimeISO8601),
)
```

利用者が使う runtime の API は、次の 4 つと、標準の変換（[6 章](#6-型の変換は-js-版の規則に合わせる)）である。

| 名前 | 役割 |
|---|---|
| `NewHandler` | subgraph の HTTP handler を作る |
| `Mount` | handler を作り、path に登録する |
| `WithScalar` | custom scalar の値の変換を登録する |
| `ScalarCodec` | 値の変換を自分で書くときの interface |

### HTTP: POST の JSON だけを受ける

endpoint が受けるのは、`Content-Type` が `application/json` の POST だけである。それ以外の method と形式は、HTTP の 4xx で拒否する。

クエリの構文の誤り、スキーマに合わないクエリ、変数の値の誤りがあると、実行を始められない。このとき runtime は、RPC を 1 つも呼ばず、`data` を出さずに `errors` だけを返す。変数の値の型は、実行の前に厳密に検査する。例えば、`Int` の変数に文字列を渡すと、ここで誤りになる。

custom scalar の値が正しい書式かどうかは、実行のときに分かる。この誤りは、その値を使う field だけのエラーになり、その field の RPC は呼ばれない。

### 実行: 並行に呼び、結果は順序に依らない

- **Query と型の field**: 同じ階層にある field の RPC は、並行に呼ぶ。
- **Mutation の root の field**: 書かれた順に 1 つずつ実行する。1 つの field の、下の階層まで終えてから、次の field に進む。
- **まとめて呼ぶ単位**: 型の field と参照では、同じ階層の、同じ field の位置である。list が入れ子になっていても、その位置にある親をまたいで集める。`_entities` では、1 つの `_entities` に渡された、同じ型のキーのすべてである。BatchGet 形の lookup の field では、operation の root にある、同じ field の選択のすべてである（[5 章](#lookup-に使える-rpc-は2-つの形がある)）。どれも、同じキーは 1 つにまとめる。
- **キーの上限**: 1 回の RPC に載せるキーの上限を宣言すると、上限ごとに分けて、並行に呼ぶ。
- **結果の使い回し**: 上の単位を超えては、しない。同じ RPC を使う field がクエリの 2 か所にあれば、それぞれの位置で呼ぶ。
- **決まった結果**: 同じクエリに RPC が同じ結果を返すなら、応答、エラー、呼ばれる RPC は、実行のたびに同じになる。並行に呼んだ RPC が終わる順には依らない。

### エラー: Connect の HTTP の応答と同じ判定にする

RPC のエラーは、GraphQL のエラーになる。何を呼び出し側に見せるかの判定は、Connect の HTTP の transport に合わせる。Connect で呼んだときに隠れる情報は、GraphQL を経由しても出ない。

| RPC の実装が返したもの | `code` | 文面 |
|---|---|---|
| 自分で作った Connect のエラー | そのエラーの code | 出す |
| 上流の RPC のエラーをそのまま | `INTERNAL` | 出さない |
| ctx の取り消し | `CANCELED` | 出さない |
| ctx の期限切れ | `DEADLINE_EXCEEDED` | 出さない |
| それ以外のエラー | `UNKNOWN` | 出さない |

`code` は、エラーの拡張情報（`extensions`）の `code` に入る。値は、Connect の code 名を大文字にしたものである。文面を出さない場合は、code 名だけを文面にする。上流の RPC のエラーでも、リクエスト自体が取り消されたか期限切れなら、`CANCELED` か `DEADLINE_EXCEEDED` にする。Connect のエラーの details は、どの場合も載せない。

例外は、runtime が Get 形の RPC で entity を取り出すときの `NOT_FOUND` である。entity が無いという意味なので、RPC のエラーにせず、見つからなかったものとして扱う。当てはまるのは、次の 3 つの場合だけである（[5 章](#5-entity-はキーと-lookup-で宣言する)）。

- **`_entities` を、Get 形の lookup の RPC で解決するとき**: その位置に null を返す。
- **Get 形の lookup の field**: null を返す。
- **参照先の entity を、Get 形の lookup の RPC で取るとき**: 参照先が見つからなかったものとして扱う。

ほかの field の RPC と、BatchGet 形の RPC が返した `NOT_FOUND` は、上の表のとおり、エラーになる。Get 形の RPC でも、上流の RPC の `NOT_FOUND` をそのまま返した場合は、上の表のとおり `INTERNAL` のエラーになるので、見つからなかったものとして扱わせるには、RPC の実装が自分で `NOT_FOUND` を作って返す（[5 章](#lookup-に使える-rpc-は2-つの形がある)）。

null を許さない field がエラーになると、GraphQL の規則により、null を許す一番近い親まで null が広がる。null になった 1 つの位置について報告するエラーは、原因の最初の 1 件だけである。`data` 全体が null になった場合も、報告するのは 1 件になる。エラーの並び順は、応答の中での位置の順である。

## 4. RPC は「親の型と field 名の組」に結び付ける

### Query も Mutation も型の field も、同じ形で宣言する

Query の field、Mutation の field、既存の型の field に、本質的な違いは無い。どれも「親の型と field 名の組に、RPC を結び付ける」宣言である。違いは引数の形だけである。1 つの RPC を複数の field に出す場合は、宣言を複数書く。

```mermaid
flowchart LR
  subgraph gql["GraphQL の側"]
    direction TB
    fld["親の型 . field 名"]
    pf["親の field の値"]
    args["引数"]
    ret["戻り値"]
    fld --- args
    fld --- ret
  end
  subgraph rpc["RPC の側（proto）"]
    direction TB
    req["request"]
    res["response"]
  end
  pf -->|"渡す"| req
  args -->|"残りの field"| req
  res -->|"取り出す"| ret
```

*図 5: 宣言が結ぶもの。宣言 1 件は、親の型と field 名の組で、field を 1 つ作る。その field の引数と戻り値が、RPC の request と response に対応する。request は「親の field の値」と「引数」で埋まり、戻り値は response から取り出す。*

宣言 1 件は、5 つの項目を持つ。オプションの名前は [8 章](#8-オプションの一覧) にある。

| 項目 | 語彙 | 意味 |
|---|---|---|
| 親の型 | GraphQL | field を足す先の型 |
| field 名 | GraphQL | できる field の名前 |
| 親からの受け渡し | GraphQL と proto | 親の field の値を request に渡す |
| 戻り値の取り出し | proto | response のどの field を返すか |
| Federation の指定 | GraphQL | entity の lookup にするか |

親の側は GraphQL の語彙で、RPC の側は proto の語彙で書く。親からの受け渡しでは、渡す元を GraphQL の field 名で、渡す先を proto の field 名で書く。

### 規則

- **GraphQL に出る条件**: 宣言が 1 件以上ある RPC だけが出る。宣言が無い RPC は出ない。
- **Query の field**: 宣言が 1 件以上ある service は、`Query` の field を 1 つ以上持たなければならない。
- **lookup**: 親の型が Query の宣言は、entity の lookup にできる。引数と戻り値に、[5 章](#lookup-の規則) の規則が加わる。
- **引数**: 親からの受け渡しで埋めなかった request の field が、引数になる。名前と null の可否は、入力の型の field と同じ規則で決まる。親の型が Mutation のときだけ、request の全体を 1 つの入力の引数（`input`）にする。
- **親から渡せる値**: 渡す元は、proto の field から作られた GraphQL の field か、他の subgraph の型のキーに限る。RPC の field、oneof の field、参照の field からは渡せない。渡す元が proto の field なら、渡す元と渡す先は、proto の型と、繰り返しかどうかが同じでなければならない。BatchGet 形の RPC では、渡す元の単一の値を、キーの一覧の要素として渡す。
- **oneof への受け渡し**: 1 つの oneof に渡せるのは、メンバー 1 つだけである。渡した oneof は、引数に出ない。
- **名指しする field**: request の側で名指しする field（受け渡しの渡す先、キーの一覧）は、runtime が値を埋めるので、GraphQL に出ていなくてよい。response の側で名指しする field（戻り値の取り出し、結果の一覧）は、出力に出る field でなければならない。
- **親の型が Query か Mutation**: 親からの受け渡しは書けない。BatchGet 形の RPC も、lookup にしなければ、通常の RPC と同じに、引数を取って 1 回呼ぶ。
- **戻り値**: 既定は response の全体で、null を許さない型になる。取り出す field を書くと、その field が戻り値になり、null の可否もその field に従う。参照にした field は取り出せない。BatchGet 形の RPC を型の field にする場合と、lookup にする場合は別で、下の項目と [5 章](#lookup-の規則) のとおりである。
- **その service に無い型を親の型にする**: 親からの受け渡しが必須である。省くとエラーになる。その型のキーが、受け渡しの渡す元から決まるからである。渡す元は、そのキー 1 つに限る。
- **BatchGet 形の RPC を型の field にする**: キーの一覧の field を、親の field に結ぶ。渡す先の field は、BatchGet 形の RPC の宣言と、親からの受け渡しの両方に書く。2 つが違うとエラーになる。runtime は、同じ階層の親をまとめて 1 回で呼び、結果をキーで照合して親ごとに分ける。
- **BatchGet 形の RPC を型の field にしたときの戻り値**: 結果の一覧から、キーで照合したものである。戻り値の取り出しは書けず、書くとエラーになる。
- **1 つのキーに複数件を返す BatchGet 形の RPC**: 型の field に使える。field は list になる。1 つのキーに 1 件を返す RPC なら、field は単一の値になる。
- **1 つのキーに 1 件を返す RPC が、同じキーの結果を 2 件以上返した場合**: そのキーを持つ親の、その field がエラーになる。
- **キーの値が未設定の親**: RPC に含めない。結果は、キーに合う結果が無い親と同じになる。未設定かどうかを区別できない field（proto3 の、`optional` の無い scalar）では、ゼロ値もキーとして送る。
- **キーに合う結果が無い親**: 単一の値の field は null を返し、list の field は空の list を返す。JS 版の runtime と同じ振る舞いである。
- **BatchGet 形の RPC を型の field にしたときの null の可否**: 単一の値の field は、null を許す型になる。list の field は、list も要素も null を許さない型（例: `[Review!]!`）になる。結果の一覧の field に付けた null の可否の指定は、この field の型には関係しない。その指定は、JS 版の規則のとおり、response の message を型として出すときと、戻り値の取り出しでその field を返すときに効く。
- **BatchGet 形でない RPC を型の field にする**: runtime は親ごとに 1 回呼ぶ。親が N 件あれば、RPC も N 回になる。
- **空の request と response**: request が `google.protobuf.Empty` なら引数は無い。response が `google.protobuf.Empty` なら、戻り値は常に真の真偽値になる。自分で定義した field の無い message は、この扱いにならない。
- **ignore した request と response**: 宣言のある RPC の request か response の message を ignore していると、エラーになる。
- **streaming の RPC**: 対象外である。宣言を書くとエラーになる。
- **RPC のエラー**: その field のエラーになる。見せる内容は [3 章](#エラー-connect-の-http-の応答と同じ判定にする) のとおりである。

null の可否は、JS 版の既存の規則で決まる。例外は 3 つある。BatchGet 形の RPC を型の field にしたときは、上の項目のとおりに決まる。lookup は、常に null を許す（[5 章](#lookup-の規則)）。入力の oneof は、[6 章](#oneof-は出力では-union入力では-oneof-input-object-にする) のとおりに決まる。

### 例: 1 つの RPC を、Query と型の両方に出す

```proto
rpc ListReviewsByUser(ListReviewsByUserRequest) returns (ListReviewsByUserResponse) {
  option (graphql.rpc) = {
    resolvers: [
      { parent: "Query", field: "reviewsByUser", response_field: "reviews" },
      {
        parent: "User"
        field: "reviews"
        response_field: "reviews"
        bindings: [{ request_field: "user_id", parent_field: "id" }]
      }
    ]
  };
}
```

```graphql
type Query {
  reviewsByUser(userId: ID!, pageSize: Int): [Review!]
}

type User @key(fields: "id") {
  id: ID!
  reviews(pageSize: Int): [Review!]
}
```

Query の側では、request の field がすべて引数になる。型の側では、利用者の ID は親から渡るので、引数から消える。`User` は他の subgraph の型なので、この subgraph では、キーと、足した field だけを持つ（[5 章](#他の-subgraph-の型は型名とキーで指す)）。

## 5. entity は、キーと lookup で宣言する

### entity の宣言

entity は、複数の subgraph にまたがって同じものだと分かる型である。entity にするには、2 つを宣言する。

- **キー**: entity にする message に宣言する。キーは単一の field で、型は string か整数（32-bit、64-bit）に限る。
- **lookup**: キーを受け取って、その entity を 1 件返す宣言である。`Query` の field の宣言に、「lookup にする」という指定を付ける。

```proto
message Review {
  option (graphql.object_type).federation = { key: ["id"] };

  string id = 1 [(graphql.field).id = true];
  string body = 2;
}

service ReviewService {
  rpc GetReview(GetReviewRequest) returns (GetReviewResponse) {
    option (graphql.rpc) = {
      resolvers: [{
        parent: "Query"
        field: "review"
        response_field: "review"
        federation: { lookup: true }
      }]
    };
  }
}
```

```graphql
type Query {
  review(id: ID!): Review
}

type Review @key(fields: "id") {
  id: ID!
  body: String!
}
```

lookup には、2 つの働きがある。

- **`Query` の field になる。** API の利用者は、ほかの field と同じように問い合わせられる。SDL では、通常の field と見分けは付かない。
- **entity を解決する RPC になる。** gateway が、ほかの subgraph からこの entity をたどるときに、runtime がこの RPC で entity を取り出す。

利用者に見せたくない lookup には、「合成後のスキーマに出さない」という指定（`internal`）を付ける。その lookup は `Query` に出ず、entity を解決する RPC としてだけ使われる。

### gateway は、`_entities` で entity に入る

Apollo Federation 2 の決まりでは、gateway は、subgraph の専用の field を使って、スキーマを読み、entity を取り出す。この field は、runtime が足す。

- **`_service { sdl }`**: SDL のファイルの、先頭のコメントを除いたものと、同じスキーマを返す。
- **`_entities(representations: ...)`**: 型名とキーの組（representation）の一覧を受け取り、同じ順で entity を返す。対象の型が 1 つも無い subgraph には、足さない。

この 2 つと、そのための型（`_Any`、`_Entity`、`_Service`）は、runtime のスキーマにだけあり、SDL のファイルには書かない。

SDL の先頭には、Federation 2.0 の決まりを使うという宣言を書く。`import` には、その subgraph が実際に使う directive（`@key`、`@shareable`）だけを書く。どちらも使わなければ、`import` を省く。

```graphql
extend schema
  @link(url: "https://specs.apollo.dev/federation/v2.0", import: ["@key"])
```

`_entities` の対象の型と、解決のしかたは、次のとおり。

- **その service の entity**: lookup に宣言した RPC で解決する。`internal` の lookup も使う。
- **field を足した他の subgraph の型**: RPC を呼ばず、キーだけを持つ object を返す。キーの値は、キーを運ぶ proto の field の型で、scalar の変換を通す。
- **参照するだけの他の subgraph の型**: 対象にならない。

型名やキーの欠落、未知の型、変換できないキー、1 つのキーに 2 件以上の結果があれば、その位置だけを null にして、エラーを付ける。ほかの位置は解決する。RPC がエラーを返した場合は、その RPC で解決するはずだった位置が、すべてエラーになる。

### lookup に使える RPC は、2 つの形がある

| 形 | RPC の request | `_entities` で RPC を呼ぶ回数 |
|---|---|---|
| Get 形 | キーを 1 つ受け取る | 違うキーごとに 1 回 |
| BatchGet 形 | キーの一覧を受け取る | 同じ型のキーをまとめて 1 回 |

できるスキーマは、どちらの形でも同じである。

```proto
rpc BatchGetReviews(BatchGetReviewsRequest) returns (BatchGetReviewsResponse) {
  option (graphql.rpc) = {
    batch: { key_field: "ids" entity_field: "reviews" entity_key: "id" }
    resolvers: [{
      parent: "Query"
      field: "review"
      federation: { lookup: true }
    }]
  };
}
```

```mermaid
sequenceDiagram
  participant R as Router
  participant G as runtime
  participant S as Connect server
  R->>G: 同じ型のキー 3 件
  G->>G: キーを集める
  G->>S: BatchGet（1 回）
  S-->>G: 見つかった entity
  G->>G: キーで照合する
  G-->>R: 3 件（無いものは null）
```

*図 6: BatchGet 形の lookup での、entity の解決。Router が、`_entities` に、同じ型のキーを 3 件渡した場合。RPC は型ごとに 1 回で、結果は順序に頼らず、キーで照合する。Get 形の lookup なら、RPC は 3 回になり、並行に呼ぶ。*

`Query` の field として問い合わせたときも、RPC の呼び方は同じ考え方である。Get 形では、field の選択 1 つにつき 1 回呼ぶ。BatchGet 形では、1 つの operation の root にある、同じ field の選択（alias 違いと、fragment の中を含む）を、まとめて 1 回で呼ぶ。

**Get 形の実行の規則**

- **引数**: request の field が、そのまま引数になる。
- **存在しないキー**: RPC が `NOT_FOUND` を返したら、その位置は null になり、`errors` には何も足さない。response の、取り出す field が未設定の場合も、null になる。
- **上流から返った `NOT_FOUND`**: RPC の実装が、上流の RPC の `NOT_FOUND` をそのまま返した場合は、`INTERNAL` のエラーになる（[3 章](#エラー-connect-の-http-の応答と同じ判定にする)）。null にするには、RPC の実装が、自分で `NOT_FOUND` を作って返す。

**BatchGet 形の実行の規則**

- **分かれる場合**: 違う型の entity は、別の RPC になる。1 回に載せるキーの上限を宣言した場合は、上限ごとに分かれる。
- **存在しないキー**: 結果の一覧に無いキーは、エラーにせず、null になる。RPC が `NOT_FOUND` を返した場合は、通常のエラーである。
- **1 つのキーに 2 件以上の結果**: そのキーの位置だけをエラーにする。
- **キーの一覧以外の request の field**: ツールは引数に出さず、runtime は値を入れない。RPC の実装には、常に未設定で届く。

### lookup の規則

- **親の型**: `Query` に限る。親からの受け渡しは書けない。
- **戻り値**: その service の entity 1 件である。list、union、scalar、`google.protobuf.Empty`、キーの無い message は返せない。
- **戻り値の取り出し**: Get 形では、response の全体か、取り出した field が、entity でなければならない。BatchGet 形では書けない。結果の一覧から、キーで照合したものが戻り値になるからである。
- **null の可否**: field の型は、常に null を許す。response の field に付けた null の可否の指定は、関係しない。
- **引数**: ちょうど 1 つで、null を許さない。entity のキーの field と、名前、GraphQL の型、proto の型が一致しなければならない。
  - Get 形では、引数を request の field から作る。request にキー以外の field があれば、proto を書く人が、その field に `(graphql.field).ignore = true` を付けて、引数に出ないようにする。付けないと、引数が 2 つ以上になるので、コード生成のエラーになる。deprecated の field は、null を許す引数になるので、キーを受け取る field には使えない。
  - BatchGet 形では、引数を entity のキーから作る。合わせる必要があるのは、キーの一覧の要素の proto の型だけである。
- **BatchGet 形の RPC**: 1 つのキーに 1 件を返すものに限る。結果の側のキーの field は、entity のキーの field でなければならない。キーの一覧以外の request の field は、Get 形と違い、ignore を付けなくても引数に出ない。ただし、値が入らないので、proto を書く人が、null を許す入力にするか、deprecated か ignore を付けておく。どれでもない field があると、コード生成のエラーになる。
- **数**: entity 1 つにつき、lookup は 1 つまでである。
- **必須の場合**: キーを持つ message を返す service には、その lookup が要る。

### 他の subgraph の型は、型名とキーで指す

他の subgraph が持つ entity は、GraphQL の型名で指す。その entity を表すための専用の message を、proto に書く必要は無い。キーは、使う場所で書く。

指し方は 2 つある。

- **参照**: 自分の message が持つ ID の field を、entity への参照として見せる。
- **field の追加**: 他の subgraph の型を親の型にして、RPC を field として足す（[4 章](#4-rpc-は親の型と-field-名の組に結び付ける)）。

```proto
message Review {
  string author_id = 3 [(graphql.field) = {
    id: true
    federation: { reference: { type: "User", key: "id", name: "author" } }
  }];
}
```

```graphql
type Review @key(fields: "id") {
  id: ID!
  author: User
}

type User @key(fields: "id", resolvable: false) {
  id: ID!
}
```

参照の規則は次のとおり。

- 参照先の型名、参照先のキーの field 名、できる field の名前は、すべて必須である。ID の field の名前から、できる field の名前を推定しない。
- 参照にした ID の field は、出力の型には出さない。入力の型は変えない。
- 参照の field は、既定で null を許す。ID がゼロ値か未設定なら null を返す。null を許さない指定の field でゼロ値か未設定なら、エラーにする。
- 繰り返しの ID は、list になる。list は既定で null を許し、要素は null を許さない（例: `[User!]`）。ゼロ値の要素や、解決して見つからなかった要素があると、エラーになり、list の全体が null になる。
- 参照にできるのは、string か整数の field だけである。自分のキーの field と、oneof のメンバーは、参照にできない。
- 参照先がその service の entity なら、runtime が、その lookup の RPC で値を取る。
  - BatchGet 形なら、同じ位置の参照をまとめて 1 回で呼ぶ。Get 形なら、同じ位置の、違うキーごとに 1 回呼ぶ。
  - 参照先が見つからなければ、単一の参照は null になり、`errors` には何も足さない。null を許さない指定の field なら、エラーになる。繰り返しの参照では、上のとおり、要素のエラーになり、list の全体が null になる。
  - 見つからなかったとみなすのは、BatchGet 形では、結果の一覧にキーが無い場合、Get 形では、RPC が `NOT_FOUND` を返した場合と、response の、取り出す field が未設定の場合である。BatchGet 形の RPC が返した `NOT_FOUND` は、通常のエラーである。

指された型がその service でどう出るかは、ビルド時に決まる。

```mermaid
flowchart TD
  q1{"この service の<br/>entity?"}
  q2{"field を<br/>足している?"}
  a["全部の field"]
  b["キーと足した field"]
  c["キーだけ<br/>（解決できない型）"]
  q1 -->|"はい"| a
  q1 -->|"いいえ"| q2
  q2 -->|"足している"| b
  q2 -->|"参照だけ"| c
```

*図 7: 指された型の出し方。その service の entity か、field を足しているかで決まる。参照と field の追加の両方がある型は、「キーと足した field」になる。*

| service の状況 | 型の出し方 | `_entities` での解決 |
|---|---|---|
| その service の entity | 全部の field | lookup の RPC |
| 他の型に field を足している | キーと足した field | キーだけの object |
| 他の型を参照するだけ | キーだけ（`resolvable: false`） | 対象にならない |

2 つ目と 3 つ目の場合、参照の field は、RPC を呼ばずに、キーだけを持つ値を返す。Router は、その型の残りの field を、その型を持つ subgraph から取る。

field を足した型では、Router は、キーを `_entities` に渡して、この subgraph に入る。この service はその型の持ち主ではないので、キーが実在するかは確かめない。足した field の RPC は、渡されたキーを親の値として呼ぶ。

キーの型は、キーを運ぶ proto の field の型から決まる。キーを運ぶ field は、参照の ID の field と、受け渡しの渡す先の field である。同じ型を指す場所どうしでは、キーの名前、GraphQL の型、proto の型が、すべて一致しなければならない。例えば、ID の指定は、すべての場所でそろえる必要がある。どちらも `ID` になる場合でも、`string` と `int32` を混ぜると、エラーになる。

### 共有の型は、明示したときだけ共有できる

Federation では、キー以外の同じ field を複数の subgraph が定義するには、「共有できる」という指定（`@shareable`）が要る。このツールでは、型の単位で指定する。複数の service が使う共有の message は、その message に「共有できる」と明示する。自動では付けない。別の概念なのに名前が同じ型が、エラーにならずに 1 つの型にまとめられるのを防ぐためである。

出力で object 型にならない message（union や scalar になるもの、ignore したもの）に指定すると、エラーになる。入力の型としてだけ使う message では、この指定は効果を持たない。

### 制約

- **キーは 1 つで、単一の field に限る。** 複合キーと、1 つの entity に複数のキーを持たせる形は扱わない。
- **entity を返す service は、その lookup を持たなければならない。** lookup の無い service では、entity の代わりに、ID の field を参照として見せる。
- **キーの field は、出力に出ていなければならない。** oneof のメンバーと繰り返しの field は、キーにできない。
- **キーと ignore は、同じ message に指定できない。**

### 実験的な方式: GraphQL Federation 仕様

`federation=graphql` は、GraphQL Foundation の [GraphQL Federation 仕様](https://graphql.github.io/graphql-federation-spec/draft/)の subgraph を出す。**この方式は、実験的なものである。** 仕様は draft で、`@lookup` などの規則を変える提案が続いている。gateway と subgraph の間の通信も、仕様に書かれていない。出力と振る舞いは、仕様の変更に合わせて、予告なく変わりうる。

選ぶのは、仕様を実装した gateway と合成の道具で、この仕様を試す場合である。proto の書き方、検査、エラー、RPC の呼び方は、`apollo2` と同じである。変わるのは、SDL の形と、runtime の専用の field だけである。

| 項目 | `apollo2` | `graphql`（実験的） |
|---|---|---|
| SDL の先頭 | `extend schema @link(...)` | 無し |
| 宣言した lookup | 通常の `Query` の field | `@lookup` の付いた `Query` の field |
| `internal` の lookup | `Query` に出さない | `@lookup @internal` の `Query` の field |
| field を足した他の型 | `_entities` で入る | 自動の lookup で入る |
| 参照するだけの型 | `@key(..., resolvable: false)` | `@key(...)` |
| runtime の専用の field | `_service`、`_entities` | 無し |

SDL のファイルと runtime のスキーマは、必ず同じ方式になる。

```mermaid
flowchart LR
  arg["plugin の引数<br/>federation"] --> plugin["plugin"]
  proto["proto"] --> plugin
  plugin --> ir["変換結果<br/>（方式を含む）"]
  plugin --> sdl["SDL の<br/>ファイル"]
  ir --> rt["runtime の<br/>スキーマ"]
  sdl -.-|"同じ方式"| rt
```

*図 8: 方式の決まり方。引数で指定した方式が、変換結果に入る。runtime は、変換結果に書かれた方式に従うので、SDL のファイルと runtime のスキーマは、必ず同じ方式になる。*

**directive**: 仕様の directive のうち使うのは、`@key`、`@lookup`、`@internal`、`@shareable` の 4 つだけである。`@lookup` は、キーから entity を取り出す field を示す。`@internal` は、合成後のスキーマに出さない field を示す。`@link` は使わない。GraphQL に組み込みの `@oneOf` と `@deprecated` は、`apollo2` と同じに出る。

**lookup**: gateway は、`_entities` ではなく、`@lookup` の付いた `Query` の field で entity に入る。Get 形と BatchGet 形の RPC の呼び方は、`Query` の field として問い合わせたときと同じである。`internal` の lookup も `Query` にあるので、subgraph に直接問い合わせれば、値が返る。

**自動の lookup**: 他の subgraph の型に field を足すと、その型に入るための lookup を、ツールが `Query` に足す。`User` に `reviews` を足した場合は、次のようになる。

```graphql
type Query {
  userById(id: ID!): User @lookup @internal
}

type User @key(fields: "id") {
  id: ID!
  reviews(pageSize: Int): [Review!]
}
```

- **名前**: 型名の先頭を小文字にしたもの、`By`、キー名の先頭を大文字にしたものを、つなげる。この名前は、`apollo2` でも予約されている（[8 章](#予約された名前)）。
- **値**: RPC を呼ばず、引数のキーだけを持つ object を返す。引数の値は、キーを運ぶ proto の field の型で、scalar の変換を通す。変換できない値は、その lookup のエラーになる。
- **順序**: 宣言した `Query` の field の後に、型名の順で並ぶ。

**スキーマの取り出し**: SDL を返す endpoint は無い。スキーマは、SDL のファイルで読む。

**directive の定義**: SDL のファイルは、仕様の例と同じく、directive を定義なしで使う。仕様を実装した合成の道具は、定義を自分で持つ。文書の中に定義を求める道具を使う場合（[付録 B](#実験的な方式について確かめた事実)）は、合成を行う側（gateway を組む側）が、その道具が求める directive の定義と、directive の引数の型の scalar の定義を、ファイルのコピーに足す。このツールの責務はファイルを出すところまでなので、ツールは定義を足さない。生成されたファイルそのものは、生成し直すと上書きされるので、書き換えない。

**扱わないもの**: 仕様のそのほかの directive（`@is`、`@require`、`@provides`、`@external`、`@override`、`@inaccessible`、`@interfaceObject`）と、1 つの操作に変数の組を複数付けるリクエスト（variable batching）は扱わない。

## 6. 型の変換は JS 版の規則に合わせる

- **すべての message を、同じ規則で変換する。** 第三者の message も、指定が無ければ通常の型になる。scalar にしたいときは、plugin の引数で指定する。
- **名前がぶつかるが別の概念である型は、既存のオプションで名前を上書きする。**

変換の規則が JS 版と違うのは、次の 4 点である。

| 項目 | この設計 | JS 版 |
|---|---|---|
| 型にする message | 到達できる型だけ | ファイルのすべての message |
| 入力の oneof | OneOf Input Object | メンバーを平らに並べた field |
| `float` の値 | 32-bit の最短の表記 | 倍精度に広げた値 |
| partial input の型 | 作らない | 作れる |

到達できる型の起点は、その service の宣言（lookup を含む）の引数と戻り値と、参照と宣言の親の型が名前で指す、その service に無い型である。最後のものは、proto の message からではなく、キーと足した field だけで作る（[5 章](#他の-subgraph-の型は型名とキーで指す)）。

このほかに、JS 版が使うオプションのうち、この設計で使えないものがある。[8 章](#8-オプションの一覧) に挙げる。

### scalar と値の変換

scalar の対応は、JS 版の既定の表（protobuf-es 用）と同じにする。

| proto の型 | GraphQL の型 |
|---|---|
| int32・uint32・sint32・fixed32・sfixed32 | `Int` |
| int64・uint64・sint64・fixed64・sfixed64 | `Int64` |
| float、double | `Float` |
| string | `String` |
| bool | `Boolean` |
| bytes | `Byte` |
| google.protobuf の wrapper の型 | 中身と同じ（null を許す） |
| google.protobuf.Timestamp | `DateTime` |
| ID の指定がある field（元の型に依らない） | `ID` |

enum と message、出力の oneof の変換も、JS 版の規則（[型の対応の文書](https://github.com/proto-graphql/proto-graphql-js/tree/main/docs/type-mapping)）のままである。入力の oneof は、[下の節](#oneof-は出力では-union入力では-oneof-input-object-にする) のとおりに変換する。

`Int` に対応する型の値が、`Int` の範囲（2147483647 まで）を超えた場合は、その field が実行時のエラーになる。範囲を超えうるのは、uint32、fixed32、uint32 の wrapper の型（`UInt32Value`）である。JS の GraphQL の実装（graphql-js）が、範囲を超えた `Int` の値をエラーにするのと同じ振る舞いである。

custom scalar（`Int64`、`Byte`、`DateTime` など）の値の変換は、mount のときに scalar ごとに登録する。JS 版が scalar の実装を利用者に登録させるのと、同じ構造である。runtime は、次の標準の変換を同梱する。

| scalar | 標準の変換 | 出力の書式 |
|---|---|---|
| `Int64` | `Int64String` | 10 進の文字列 |
| `Byte` | `ByteBase64` | 標準の base64（padding あり） |
| `DateTime` | `DateTimeISO8601` | RFC 3339 の UTC（末尾は `Z`） |

- `Int64` の入力は、10 進の文字列か整数を受ける。
- `Byte` の入力は、出力と同じ書式だけを受ける。URL 用の base64 と、padding の無いものは受けない。
- `DateTime` の出力は、秒未満をナノ秒まで出し、末尾の 0 を省く。入力は、UTC 以外のオフセットも受ける。オフセットの無いものは受けない。

`float` の値は、32-bit の浮動小数点数として読み戻せる最短の表記で出す。例えば `0.1` は `0.1` になる。JS 版は、倍精度に広げた `0.10000000149011612` を出す。`NaN` と無限大は、JSON の数値で表せないので、その field が実行時のエラーになる。

### oneof は、出力では union、入力では OneOf Input Object にする

OneOf Input Object は、「ちょうど 1 つの field だけを渡す」という制約を持つ入力の型である。GraphQL の仕様の 2025 年 9 月版で定められ、`@oneOf` を付けて宣言する。proto の oneof を、入力でもスキーマの型で表せる。

入力の形は、出力の union と対称にする。message の中の oneof と、`squash_union` を付けた message の、2 つの形がある。

**message の中の oneof**: 出力では、oneof 1 つが、union を返す field 1 つになる。入力でも、oneof 1 つが、OneOf Input Object を受ける field 1 つになる。

```proto
message Parent {
  string normal = 1;
  oneof content {
    Blog blog = 2;
    Video video = 3;
  }
}
```

```graphql
# 出力
type Parent {
  normal: String!
  content: ParentContent
}
union ParentContent = Blog | Video

# 入力
input ParentInput {
  normal: String!
  content: ParentContentInput
}
input ParentContentInput @oneOf {
  blog: BlogInput
  video: VideoInput
}
```

**`squash_union` を付けた message**: 出力では、message そのものが union になる。入力でも、message そのものが OneOf Input Object になる。oneof の名前の field は、間に挟まない。

```proto
message Content {
  option (graphql.object_type).squash_union = true;
  oneof content {
    Blog blog = 1;
    Video video = 2;
  }
}

message Post {
  string title = 1;
  Content content = 2;
}
```

```graphql
# 出力
type Post {
  title: String!
  content: Content
}
union Content = Blog | Video

# 入力
input PostInput {
  title: String!
  content: ContentInput
}
input ContentInput @oneOf {
  blog: BlogInput
  video: VideoInput
}
```

2 つの形の対応は、次のとおり。

| 項目 | message の中の oneof | `squash_union` の message |
|---|---|---|
| 出力の型 | oneof から作る union | message の名前の union |
| 入力の型の名前 | union の名前 + `Input` | message の名前 + `Input` |
| 入力の型の field | oneof のメンバー | oneof のメンバー |
| 入力の型を使う field | oneof の名前の field | その message を型に持つ field |

- request の message に oneof があれば、Query と型の field では、その oneof が引数 1 つになる。親からの受け渡しが oneof のメンバーを結ぶ場合は、その oneof の引数は出ない。
- request の message そのものに `squash_union` があれば、Query と型の field では、oneof の名前の引数 1 つになり、その型は message の入力の型（表の右の列）になる。Mutation では、引数 `input` の型が、その OneOf Input Object になる。
- 型の中での field の順は、出力でも入力でも、通常の field が先で、oneof の field がその後である。引数の順も同じである。
- oneof のコメントは、入力の field（引数）と、OneOf Input Object の型の、両方の description になる。
- message の中の oneof から作る入力の field と引数の null の可否は、出力の union の field と同じに決まる。既定では null を許す。oneof に `Required` のコメントがあれば、null を許さない型になる。ただし、deprecated の入力の field は、`Required` があっても null を許す。oneof に限らない、入力の一般の規則である。
- message の中の oneof に `Output only` のコメントがあれば、その oneof は入力に出ない。`Input only` のコメントがあれば、出力に出ない。どちらもエラーにはならない。
- OneOf Input Object の field（oneof のメンバー）は、null を許す型でなければならない。仕様がそう定めている。メンバーに、null を許さない指定（`(graphql.field).input_nullability` の `NON_NULL`、または `Required` のコメント）があると、コード生成のエラーになる。
- OneOf Input Object の field を渡さないことと、`null` を渡すことは別で、`null` を渡すと誤りになる。
- 出力の union のメンバーは、object 型になる message に限る。scalar や enum のメンバーがあると、コード生成のエラーになる。入力のメンバーには、scalar と enum も使える。
- message の中の oneof に、入力に出るメンバーが 1 つも無ければ、その field（引数）も OneOf Input Object も出さない。
- `squash_union` の message では、oneof が message の中身のすべてなので、oneof のコメントは「その message が、その向きにしか出ない」という意味になる。次の使い方は、コード生成のエラーになる。
  - oneof に `Output only` のコメントがある message を、入力に使う。`Input only` のコメントがある message を、出力に使う。
  - メンバーごとのコメントや ignore で、使う向きに出るメンバーが 1 つも無くなった message を、その向きに使う。

入力の型は、有限の値を 1 つ以上作れなければならない。値を作れない入力の型が変換結果に入ると、コード生成のエラーになる。例えば次の message は、唯一のメンバーが自分自身なので、値が無限に入れ子になる。

```proto
message SelfOnly {
  option (graphql.object_type).squash_union = true;
  oneof content {
    SelfOnly self = 1;
  }
}
```

エラーになるのは、次の形である。

- `squash_union` の message の、入力に出るメンバーが、どれも自分自身に戻るしかない。
- oneof に `Required` のコメントがあり、入力に出るメンバーが、どれも、その oneof を持つ message に戻るしかない。
- 通常の入力の型が、null を許さない field だけで循環している。oneof が無くても起きる。

循環があっても、値を作れるならエラーにならない。循環の途中に、通常の入力の型の null を許す field か list の field、または、戻らないメンバーを持つ oneof があれば、そこで入れ子を止められる。OneOf Input Object のメンバーは、型の上では null を許すが、`null` を渡せないので、入れ子を止める場所にはならない。

subgraph のスキーマに `@oneOf` が入るので、gateway の側（composition と Router）も `@oneOf` を扱える必要がある。

### proto のコメントは、GraphQL の description として公開される

message、field、RPC、enum、oneof の前に書いたコメントは、そのまま GraphQL の description になる。description は SDL のファイルに書かれ、合成後のスキーマにも引き継がれうる。endpoint を呼べる誰もが、`_service { sdl }` でも読める。公開する型と RPC の proto に、内部向けのコメントを書かないように注意する。

## 7. 誤りは、ほぼすべてコード生成の時点で分かる

subgraph の範囲が、service のファイルとその import で閉じるので、plugin は subgraph の全体を検査できる。

```mermaid
flowchart LR
  g["コード生成"] --> m["mount（起動時）"]
  m --> r["リクエストの実行"]
  g -.- gn["オプションの誤り<br/>subgraph の矛盾"]
  m -.- mn["登録の漏れ<br/>server との食い違い"]
```

*図 9: 誤りを検出する場所。設計上の誤りはコード生成で止まる。起動時に残るのは、登録の漏れと、変換結果が server や runtime と食い違う誤りだけである。リクエストの実行で起きるのは、クエリの誤り、RPC のエラー、値が型の範囲を超えた場合のように、リクエストとデータに依るものだけである。*

**コード生成で分かる誤り（オプション 1 つを見れば分かるもの）**

- オプションが指す proto の field が無い、または型が合わない
- 複合キー。または、キーの field が、string か整数の単一の field でない、oneof のメンバーである、出力に出ない
- キーか「共有できる」の指定と、ignore の併用
- 参照の必須の項目が欠けている。または、参照にした field が、string か整数でない、自分のキーである、oneof のメンバーである
- 親の型が Query か Mutation なのに、親からの受け渡しがある
- streaming の RPC に、宣言がある
- 宣言のある RPC の request か response の message を、ignore している
- 戻り値の取り出しが、参照の field か、出力に出ない field を指している。または、response が `google.protobuf.Empty` なのに、戻り値の取り出しがある
- BatchGet 形の RPC の宣言に、必須の項目が欠けている、または、キーの一覧と、結果の側のキーの型が違う
- BatchGet 形の RPC を型の field にする宣言で、渡す先の field がキーの一覧の field と違う
- BatchGet 形の RPC を型の field にする宣言に、親からの受け渡しが無い、または戻り値の取り出しがある
- lookup の親の型が、Query でない
- lookup の戻り値が、entity 1 件でない（list、scalar、`google.protobuf.Empty`、キーの無い message など）
- lookup の引数が 1 つでない。または、名前、GraphQL の型、proto の型が、entity のキーと合わない、null を許す
- BatchGet 形の lookup の RPC が、1 つのキーに複数件を返すものである。または、結果の側のキーの field が entity のキーの field と違う、戻り値の取り出しがある、request に、キーの一覧のほかに、null を許さない入力がある
- lookup でない宣言に、「合成後のスキーマに出さない」という指定がある
- `squash_union` の message が、oneof 1 つだけの形でない、または oneof の外に field がある
- 入力に出る oneof のメンバーに、null を許さない指定がある
- plugin の引数 `scalar=` で対応づける先が、組み込みの scalar 以外の、予約された型の名前（[8 章](#予約された名前)）である
- plugin の引数 `federation` が無い、値が空か未知である、または、違う値を 2 回指定している。無い、空、未知の場合のエラーは、選べる値を案内する
- 使えないオプションの指定（[8 章](#8-オプションの一覧)）、使えない proto の形（[9 章](#9-扱わないものとまだ決まっていないもの)）、plugin の引数の誤り

**コード生成で分かる誤り（service 1 つ分の subgraph を組み立てて分かるもの）**

- 別の message、enum、oneof から作る型が、同じ GraphQL の型名になる
- GraphQL の名前として正しくない、または予約された名前（[8 章](#予約された名前)）と同じになる
- 同じ親の型に、同じ名前の field が 2 つできる。引数、入力の型の field、enum の値の名前も同じである
- GraphQL の宣言があるのに、`Query` の field が 1 つも無い
- キーを持つ message が出力の型として出るのに、lookup が無い、または 2 つ以上ある
- 参照先がその service の型なのに、entity でない、またはキーが合わない
- 親の型や参照先の型が、object 型ではなく、入力の型、enum、union、scalar である
- 親の型がその service の型なのに、渡す元の field が無い、または型が合わない
- その service に無い型を親の型にしているのに、親からの受け渡しが無い
- その service に無い型を指す場所どうしで、キーの名前、GraphQL の型、proto の型のどれかが食い違う
- field を足した他の subgraph の型のために予約した名前（[8 章](#予約された名前)）が、`Query` の field の名前や、別の型のために予約した名前と同じになる
- object 型にならない message に、キーか「共有できる」の指定がある
- Mutation の request や、取り出しの無い response が、scalar や union になる
- 出力の union に、出力に出るメンバーが 1 つも無い。または、enum に、GraphQL に出る値が 1 つも無い
- `squash_union` の message を、oneof のコメント（`Input only`、`Output only`）が示す向きと逆の向きに使っている。または、使う向きに出るメンバーが 1 つも無い
- 有限の値を 1 つも作れない入力の型ができる（[6 章](#oneof-は出力では-union入力では-oneof-input-object-にする)）

**コード生成で分かる誤り（1 回の実行で出すファイルの全体を見て分かるもの）**

- 出力するファイルのパスが重なる、または、大文字と小文字だけが違う（[3 章](#ビルド時-plugin-が変換結果を-go-に埋め込みsdl-のファイルを出す)）

**mount で分かる誤り**

- 変換結果が使う RPC が、server に登録されていない
- 変換結果の形式のバージョンか方式を、runtime が扱えない
- 変換結果の内容（message、field、型、oneof、lookup など）が、server に登録された descriptor と食い違う。proto の変更の後に、片方だけを生成し直した場合などに起きる
- subgraph が使っている scalar の値の変換が、登録されていない
- 値の変換の登録の誤り（組み込みの scalar への登録、同じ scalar の 2 重の登録など）
- 組み込みの scalar と proto の型の組を、runtime が扱えない（`int64` を `String` に対応させた場合など）

mount は、誤りが 1 つでもあれば失敗し、endpoint を登録しない。

## 8. オプションの一覧

`graphql/schema.proto` への変更は、次のとおり。着地済みの定義からの差分で示す。

```proto
 message GraphqlObjectTypeOptions {
   // ...（既存の項目）
+  GraphqlObjectTypeFederationOptions federation = 5;
 }

+message GraphqlObjectTypeFederationOptions {
+  // entity のキー。この message の field を proto の名前で書く。単一の field だけ。
+  repeated string key = 1;
+  // 共有できる型にする。
+  bool shareable = 2;
+}

 message GraphqlFieldOptions {
   // ...（既存の項目）
+  GraphqlFieldFederationOptions federation = 20;
 }

+message GraphqlFieldFederationOptions {
+  GraphqlReferenceOptions reference = 1;
+}

+message GraphqlReferenceOptions {
+  string type = 1;  // 参照先の GraphQL の型名
+  string key = 2;   // 参照先のキーの GraphQL の field 名
+  string name = 3;  // 出力の型に出す field の名前
+}

 message GraphqlRpcOptions {
   bool ignore = 1;
-  GraphqlOperation operation = 2;
-  string name = 3;
-  string expose_field = 4;
+  reserved 2 to 4, 10;
   GraphqlRpcBatchOptions batch = 5;
+  repeated GraphqlRpcResolver resolvers = 6;
 }

+message GraphqlRpcResolver {
+  string parent = 1;          // "Query"、"Mutation"、または GraphQL の型名
+  string field = 2;           // GraphQL の field 名。省略すると RPC 名の camelCase
+  repeated GraphqlRpcBinding bindings = 3;
+  string response_field = 4;  // response のうち戻り値にする field。省略すると全体
+  GraphqlRpcResolverFederationOptions federation = 5;
+}

+message GraphqlRpcBinding {
+  string request_field = 1;   // proto の field 名
+  string parent_field = 2;    // 親の GraphQL の field 名
+}

+message GraphqlRpcResolverFederationOptions {
+  bool lookup = 1;            // field を entity の lookup にする
+  bool internal = 2;          // 合成後のスキーマに出さない。lookup が要る
+}

-enum GraphqlOperation { ... }
```

本文の用語と、オプションの対応は次のとおり。

| 本文の用語 | オプション |
|---|---|
| RPC を field にする宣言 | `(graphql.rpc).resolvers` |
| 親の型 | `resolvers.parent` |
| field 名 | `resolvers.field` |
| 親からの受け渡し | `resolvers.bindings` |
| 戻り値の取り出し | `resolvers.response_field` |
| BatchGet 形の RPC の宣言 | `(graphql.rpc).batch`（既存） |
| lookup にする指定 | `resolvers.federation.lookup` |
| 合成後のスキーマに出さない指定 | `resolvers.federation.internal` |
| entity のキー | `(graphql.object_type).federation.key` |
| 共有できる型 | `(graphql.object_type).federation.shareable` |
| 参照 | `(graphql.field).federation.reference` |

`(graphql.rpc).batch` は、項目をそのまま使う。変えるのは 1 点で、キーの一覧の field と、結果の一覧の field を必須にする。項目は次のとおり。

| 項目 | 意味 |
|---|---|
| `key_field` | request の、キーの一覧の field（必須） |
| `entity_field` | response の、結果の一覧の field（必須） |
| `entity_key` | 結果の側の、キーの field（必須） |
| `group` | 1 つのキーに複数件を返す RPC にする |
| `max_batch_size` | 1 回の RPC に載せるキーの上限 |

省略できる項目と既定値は、次のものに限る。

| 項目 | 省略したときの既定値 |
|---|---|
| `resolvers.field` | RPC 名の camelCase |
| `resolvers.response_field` | response の全体（BatchGet 形の型の field と lookup では書けない） |
| `resolvers.bindings` | 無し（すべて引数になる） |
| `resolvers.federation` | lookup にしない |
| `resolvers.federation.internal` | 合成後のスキーマに出す |
| 参照の field の nullability | null を許す |

plugin の引数の `federation` には、既定値が無い。

`resolvers.bindings` を省略できるのは、親の型が Query・Mutation・その service の型のときである。その service に無い型を親の型にする宣言と、BatchGet 形の RPC を型の field にする宣言では、省略できない。

### 使えないオプションと、効果の無いオプション

`graphql/schema.proto` のオプションは、すべての field について扱いが決まっている。扱いは、変換に使う、コード生成のエラーにする、何もしない、のどれかである。指定が黙って無視されることを防ぐため、変換の結果を変えるはずのオプションを扱えない場合は、エラーにする。

**エラーにするもの**

| オプション | 理由 |
|---|---|
| `(graphql.field).skip_resolver` | 手書きの resolver を呼ぶ口が無い |
| `(graphql.object_type).interface` | interface を扱わない |
| `(graphql.schema).requests_as_inputs` | request の型名の変更を扱わない |
| `(graphql.schema).responses_as_payloads` | response の型名の変更を扱わない |

`skip_resolver` がエラーになるのは、その field が出力に出る場合である。field を出さないようにするには、`(graphql.field).ignore` を使う。

**何もしないもの**

| オプション | 理由 |
|---|---|
| `(graphql.schema).ignore_requests` | 到達できる型だけを出すので不要 |
| `(graphql.schema).ignore_responses` | 到達できる型だけを出すので不要 |
| `(graphql.field).partial_input_nullability` | partial input の型を作らない |
| `(graphql.input_type).no_partial` | partial input の型を作らない |

残りは、すべて変換に使う。適用の範囲に注意が要るのは、次のものである。

- **ignore**: 型を ignore すると、その型を使う field も出ない。出力の型、引数、入力の型のどれでも同じである。`(graphql.input_type).ignore` は、入力の側だけに効く。
- **`squash_union`**: 出力の型と入力の型の両方に効く（[6 章](#oneof-は出力では-union入力では-oneof-input-object-にする)）。
- **entity のキーと「共有できる」の指定**: 出力の型だけに効く。
- **oneof のメンバーになる field**: 出力では union のメンバーになり、field 名も null の可否も持たないので、`(graphql.field)` の `name` と `output_nullability` は、出力に効かない。入力では OneOf Input Object の field になるので、`name` は効き、`input_nullability` の `NON_NULL` はエラーになる。

### plugin の引数

| 引数 | 意味 |
|---|---|
| `federation=apollo2` | subgraph の方式（必須）。実験的な `graphql` も選べる |
| `scalar=<proto の型>=<GraphQL の型>` | scalar の対応を上書きする（JS 版と同じ） |
| `shareable=<message の完全修飾名>` | 共有できる型にする |
| `paths`・`module`・`M` | Go の plugin の標準の引数 |

`shareable` は、proto を編集できない message のためにある。`scalar` で proto の scalar の対応を変えても、wrapper の型の対応は変わらない。wrapper の型は、message の完全修飾名で別に指定する。対応づける先に使えない名前は、[次の節](#予約された名前) に挙げる。これ以外の引数は、エラーにする。SDL のファイルを出さない引数や、場所を変える引数は無い。

`federation` は、1 回の実行の対象のすべての service に効く。同じ値を 2 回指定してもよいが、違う値を指定するとエラーになる。`federation` の誤りがあると、ファイルを 1 つも出さない。

### 予約された名前

次の名前は、どちらの方式でも、proto から作る型と field に使えない。方式を切り替えたときに、proto を直す必要が出ないようにするためである。

| 種類 | 名前 |
|---|---|
| GraphQL の型 | `Query`、`Mutation`、`Subscription`、組み込みの scalar |
| GraphQL Federation 仕様の型 | `FieldSelectionSet`、`FieldSelectionMap` |
| runtime が使う型 | `_Any`、`_Entity`、`_Service`、`federation__FieldSet`、`link__Import`、`link__Purpose` |
| `Query` の field | `_service`、`_entities` |

- proto から作る型の名前（message、enum、oneof などから作る名前）は、変換のときに、その subgraph の SDL に実際に出る名前だけを検査する。例えば、入力だけに使う message `Query` は、`QueryInput` という名前になるので、使える。
- `_service` と `_entities` は、`Mutation` の field や、型の field の名前には使える。
- 他の subgraph の型に field を足すと、`<型名>By<キー名>` の形の `Query` の field の名前（`User` のキー `id` なら `userById`）も、使えなくなる。実験的な方式が、この名前の field を `Query` に足すからである。
- `internal` の lookup の名前も、同じ理由で、`Query` に出る field と同じに、名前の重なりを検査する。
- 型の名前として使えない名前は、plugin の引数 `scalar=` で対応づける先にも使えない。ただし、組み込みの scalar（`Int`、`Float`、`String`、`Boolean`、`ID`）には、対応づけられる。対応づける先の名前は、SDL に scalar として出るので、予約された名前と同じだと、生成は通っても、mount か合成で失敗するからである。この検査は、変換の前に、引数の値だけを見て行う。そのため、対応づけた scalar を subgraph が使わない場合でも、エラーになる。

### 導入と移行の注意

- 方式を切り替えるには、`federation` の値を変えて、生成し直す。proto と、Go の server の mount のコードは、変えなくてよい。生成物のパスは方式によらず同じなので、両方の方式を出すときは、出力先を分けて 2 回実行する。実験的な方式の制限は、[5 章](#実験的な方式-graphql-federation-仕様) にある。
- 利用者がこの設計のオプションを使うには、新しいオプションを含む版の `graphql/schema.proto` が、Buf Schema Registry に公開されている必要がある。
- 置き換える `operation`・`name`・`expose_field` は、experimental として着地済みである。JS 版の main には、これらを使うコードは無い。使っているのは未マージの PR（[proto-graphql-js#541](https://github.com/proto-graphql/proto-graphql-js/pull/541)）で、その PR は作り直しになる。この repo の外に利用者がいるかは、確かめていない。
- `batch.key_field` と `batch.entity_field` は、今の定義では、該当する field が 1 つだけなら省略でき、ツールが推論する。この推論をやめる。JS 版のマージ済みの plugin（protoc-gen-dataloader）はこの推論を実装しているので、その振る舞いも変えることになる。

## 9. 扱わないものと、まだ決まっていないもの

**扱わないもの**

*Federation*

- SDL のファイルをレジストリに送ること、composition、合成の結果の検査
- 複合キー、1 つの entity に複数のキーを持たせる形
- lookup を持たない service が、entity を返す形
- 1 つの subgraph で、2 つの方式を同時に出すこと
- 実験的な方式で扱わないもの（[5 章](#実験的な方式-graphql-federation-仕様)）
- Apollo Federation 2 のそのほかの directive（`@external`、`@requires`、`@provides`、`@override`、`@inaccessible`、`@tag` など）と、Apollo Federation 1

*GraphQL と HTTP*

- Subscription と、streaming の RPC
- introspection（`__schema`、`__type`）。スキーマは、SDL のファイルか、`_service { sdl }` で読む
- GET のリクエスト、複数の操作を配列にまとめたリクエスト
- Connect のエラーの details と、response のヘッダの伝播

*proto と型*

- editions の proto（proto2 と proto3 は扱う）
- map の field
- 同じ番号の値を持つ enum（`allow_alias`）
- 出力の oneof のうち、同じ型のメンバーが複数あるもの
- interface、partial input の型、`requests_as_inputs`、`responses_as_payloads`

**まだ決まっていないもの**

| 項目 | 決まると進むこと |
|---|---|
| JS 版の追従の進め方 | 2 つの実装の規則をそろえること |
| JS 版との適合テストの形 | 2 つの実装のずれの検査 |

JS 版の追従の対象は、入力の oneof、`batch` の推論をやめること、`id` の実装、参照と `resolvers` の実装である。

適合テストは、同じ proto から、Go 版と JS 版が同じスキーマと同じ実行結果を出すことを確かめるテストを指す。

実行時の性能は、測っていない。

## 付録 A. 通しの例

reviews の service が Review を持ち、users の service（別の subgraph）が User を持つ例である。

```proto
syntax = "proto3";

package reviews.v1;

import "graphql/schema.proto";

option go_package = "github.com/proto-graphql/proto-graphql/go/examples/reviews/gen/reviews/v1;reviewsv1";

message Review {
  option (graphql.object_type).federation = { key: ["id"] };

  string id = 1 [(graphql.field).id = true];
  string body = 2;
  // Reference to the User type owned by the users service.
  string author_id = 3 [(graphql.field) = {
    id: true
    federation: { reference: { type: "User", key: "id", name: "author" } }
  }];
}

message GetReviewRequest {
  string id = 1 [(graphql.field).id = true];
}

message GetReviewResponse {
  Review review = 1;
}

message CreateReviewRequest {
  string body = 1;
  string author_id = 2 [(graphql.field).id = true];
}

message CreateReviewResponse {
  Review review = 1;
}

message ListReviewsByUserRequest {
  string user_id = 1 [(graphql.field).id = true];
  optional int32 page_size = 2;
}

message ListReviewsByUserResponse {
  repeated Review reviews = 1;
}

service ReviewService {
  // Query.review (lookup of the Review entity).
  rpc GetReview(GetReviewRequest) returns (GetReviewResponse) {
    option (graphql.rpc) = {
      resolvers: [{
        parent: "Query"
        field: "review"
        response_field: "review"
        federation: { lookup: true }
      }]
    };
  }

  // Mutation.createReview
  rpc CreateReview(CreateReviewRequest) returns (CreateReviewResponse) {
    option (graphql.rpc) = { resolvers: [{ parent: "Mutation" }] };
  }

  // Query.reviewsByUser and User.reviews.
  rpc ListReviewsByUser(ListReviewsByUserRequest) returns (ListReviewsByUserResponse) {
    option (graphql.rpc) = {
      resolvers: [
        { parent: "Query", field: "reviewsByUser", response_field: "reviews" },
        {
          parent: "User"
          field: "reviews"
          response_field: "reviews"
          bindings: [{ request_field: "user_id", parent_field: "id" }]
        }
      ]
    };
  }
}
```

コード生成は、この service の SDL のファイルとして、次の `reviews.v1.ReviewService.graphql` を出す（`federation=apollo2`）。

```graphql
# Code generated by protoc-gen-graphqlconnect. DO NOT EDIT.
#
# Source: reviews/v1/reviews.proto
# Service: reviews.v1.ReviewService
# Federation: apollo2

extend schema
  @link(url: "https://specs.apollo.dev/federation/v2.0", import: ["@key"])

type Query {
  """Query.review (lookup of the Review entity)."""
  review(id: ID!): Review
  """Query.reviewsByUser and User.reviews."""
  reviewsByUser(userId: ID!, pageSize: Int): [Review!]
}

type Mutation {
  """Mutation.createReview"""
  createReview(input: CreateReviewRequestInput!): CreateReviewResponse!
}

type CreateReviewResponse {
  review: Review
}

type Review @key(fields: "id") {
  id: ID!
  body: String!
  """Reference to the User type owned by the users service."""
  author: User
}

type User @key(fields: "id") {
  id: ID!
  """Query.reviewsByUser and User.reviews."""
  reviews(pageSize: Int): [Review!]
}

input CreateReviewRequestInput {
  body: String!
  authorId: ID!
}
```

`review` は、`Review` の、Get 形の lookup である。`User` は、users の service が持つ型である。この subgraph では、キーと、足した field だけを持つ。gateway は、`Review` にも `User` にも、runtime が足す `_entities` で入る。`Review` は GetReview で解決し、`User` はキーだけを返す。RPC と field のコメントは、description として出ている。

`User` のキーの型が `ID` になるのは、値を渡す 2 つの field（`author_id` と `user_id`）の両方に、ID の指定があるからである。片方だけに指定があると、キーの型が食い違い、コード生成のエラーになる。

### 実験的な方式の SDL

同じ proto で、実験的な `federation=graphql` を指定した場合は、次のとおり。

```graphql
# Code generated by protoc-gen-graphqlconnect. DO NOT EDIT.
#
# Source: reviews/v1/reviews.proto
# Service: reviews.v1.ReviewService
# Federation: graphql

type Query {
  """Query.review (lookup of the Review entity)."""
  review(id: ID!): Review @lookup
  """Query.reviewsByUser and User.reviews."""
  reviewsByUser(userId: ID!, pageSize: Int): [Review!]
  userById(id: ID!): User @lookup @internal
}

type Mutation {
  """Mutation.createReview"""
  createReview(input: CreateReviewRequestInput!): CreateReviewResponse!
}

type CreateReviewResponse {
  review: Review
}

type Review @key(fields: "id") {
  id: ID!
  body: String!
  """Reference to the User type owned by the users service."""
  author: User
}

type User @key(fields: "id") {
  id: ID!
  """Query.reviewsByUser and User.reviews."""
  reviews(pageSize: Int): [Review!]
}

input CreateReviewRequestInput {
  body: String!
  authorId: ID!
}
```

違うのは、先頭の `@link` の宣言が無いことと、`review` に `@lookup` が付くこと、`User` に入るための `userById` を、ツールが自動で足していることである。

## 付録 B. 確かめた事実

設計の前提にした事実と、確かめた場所である。

| 事実 | 確かめた場所 |
|---|---|
| Connect の server を名前で呼ぶと、interceptor が動く | [connect-go の v2 のガイド](https://github.com/connectrpc/connect-go/blob/main/docs/v2-guide.md) |
| 同じ構造で REST を足す先行例がある | [vanguard-go](https://github.com/connectrpc/vanguard-go) |
| Go のコード生成はコメントを落とす | [protobuf-go の reflect.go](https://github.com/protocolbuffers/protobuf-go/blob/master/cmd/protoc-gen-go/internal_gengo/reflect.go) |
| protoc は import のコメントも plugin に渡す | [protobuf の command_line_interface.cc](https://github.com/protocolbuffers/protobuf/blob/main/src/google/protobuf/compiler/command_line_interface.cc) |
| 変換ルールがコメントを使う | [codegen-core の util.ts](https://github.com/proto-graphql/proto-graphql-js/blob/main/packages/%40proto-graphql/codegen-core/src/types/util.ts) |
| 範囲を超えた `Int` の値はエラーになる | [graphql-js の scalars.ts](https://github.com/graphql/graphql-js/blob/main/src/type/scalars.ts) |
| scalar の既定の対応 | [codegen-core の options.ts](https://github.com/proto-graphql/proto-graphql-js/blob/main/packages/%40proto-graphql/codegen-core/src/types/options.ts) |
| OneOf Input Object の field は null を許す型に限る | [GraphQL の仕様（2025 年 9 月版）](https://spec.graphql.org/September2025/) |
| 値を作れない OneOf Input Object は、スキーマの誤りになる | [GraphQL の仕様の 2026 年 9 月版の告知](https://graphql.org/blog/2026-11-13-september-2026-graphql-spec/) |

次の事実は、2026-12-29 の時点で確かめた。

**広く使われている gateway の部品**: `@graphql-tools/federation` の `getStitchedSchemaFromSupergraphSdl` を直接使うと（4.4.12 と 6.0.19）、entity の解決で `_entities` を呼ぶ。

**`federation=apollo2` の subgraph と gateway**: 付録 A の subgraph と、Apollo の決まりで書いた別の subgraph を、`@theguild/federation-composition` 0.25.0 で合成し、`@graphql-tools/federation` 4.4.12 を直接使って実行した。

- 合成のエラーは無かった。
- subgraph をまたぐ query と mutation が通った。
- gateway は、付録 A の subgraph の `_entities` に、representation を送った。
- 存在しないキーは、null になった。

### 実験的な方式について確かめた事実

仕様についての事実は、2026-12-28 の時点の draft で確かめた。

| 事実 | 確かめた場所 |
|---|---|
| 仕様は「Stage 0: Preliminary」で、細部が変わりうる | [仕様の repo の README](https://github.com/graphql/graphql-federation-spec) |
| lookup は、引数が無い、または list を返すとエラーになる | [GraphQL Federation 仕様](https://graphql.github.io/graphql-federation-spec/draft/)の composition の章 |
| null を許さない型を返す lookup は、警告になる | 同上 |
| 仕様に、キーの一覧をまとめて解決する lookup は無い | 同上 |
| 仕様に、SDL の渡し方と、gateway と subgraph の間の通信の決まりは無い | 同上 |

**`@lookup` を扱わない部品**: 次の事実は、2026-12-29 の時点で確かめた。

- `@graphql-tools/federation` の `getStitchedSchemaFromSupergraphSdl` を直接使うと（4.4.12 と 6.0.19）、`@lookup` の field は使わない。`@lookup` を扱う処理は、その上に載る層（Hive Gateway が使うもの）にある。
- `@theguild/federation-composition`（0.25.0 と 0.27.3）は、`@lookup` と `@internal` を、「Unknown directive」のエラーで拒む。

**`federation=graphql` の subgraph と gateway**: 付録 A の実験的な方式の SDL のファイルと、別に用意した users の subgraph（`user(id: ID!): User @lookup` を持つ）を、`@graphql-mesh/fusion-composition` 0.12.11 で合成し、Hive Gateway 3.5.0（`@graphql-tools/federation` 6.0.19）で実行した。2026-12-28 に確かめ、2026-12-29 の時点でも、同じ gateway で動いた。

- `review` から `author { name }`、`user` から `reviews` と、その往復のように、subgraph をまたぐクエリが通った。
- 存在しない ID の lookup は、null になった。
- `@internal` の lookup は、公開のスキーマに出なかった。
- gateway は、複数の lookup を、1 つの operation に alias でまとめて送った。variable batching は使わなかった。

この版の合成の道具には、directive の定義について、仕様の例と違う点がある。

- SDL に `@internal` の定義（`directive @internal on OBJECT | FIELD_DEFINITION`）が無いと、「Unknown directive」のエラーになる。このツールは定義を足さないので、この版で合成するときは、合成を行う側（gateway を組む側）が、SDL のファイルのコピーに、この定義を足す。`@key` と `@lookup` は、定義が無くても通る。
- 仕様どおりの `@key` の定義（`fields: FieldSelectionSet!`）を SDL に書くと、拒まれる。

## 付録 C. 判断の経緯

採らなかった案とその理由は、[decision-log.md](./decision-log.md) にある。
