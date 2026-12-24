# connect-go の service を、手書きなしで Federation の subgraph にする設計

## この文書について

- **読み手**: protobuf・Connect・GraphQL Federation を使うエンジニアで、この件をまだ知らない人。
- **問い**: connect-go v2 の service を、GraphQL の実装を手で書かずに Federation の subgraph にするには、proto に何を書き、ツールはどう動くのか。
- **結論**: proto にアノテーションを書いてコード生成を回し、Go の server に 1 行足すと、proto の service 1 つが 1 つの subgraph になり、RPC の実装と interceptor はそのまま使われる。
- **頼みたいこと**: この設計に沿ってオプションの変更と Go 版の実装を進めるので、オプションの形と規則に異論があれば、この文書の PR にコメントしてほしい。
- **前提**: 設計の骨格が決まった段階で、実装はまだ無い。対象は connect-go v2 で、着地済みの experimental な RPC 用オプションの一部を置き換える。

採らなかった案とその理由は、[判断の経緯](./decision-log.md) に分けてある。

## 1. 使う側は、proto に書いて、生成して、mount するだけになる

サービスのチームがすることは 3 つである。

**1. proto の RPC にアノテーションを書く。**

```proto
service ReviewService {
  rpc GetReview(GetReviewRequest) returns (GetReviewResponse) {
    option (graphql.rpc) = {
      resolvers: [{ parent: "Query", field: "review", response_field: "review" }]
    };
  }
}
```

**2. `buf generate` を回す。** Go 製の plugin が、service 1 つ分の subgraph の内容を Go のファイルに埋め込む。

**3. Go の server に、mount の 1 行を足す。** mount は、HTTP の path に、GraphQL を受ける handler を登録することを指す。（パッケージ名と関数名は仮）

```go
err := graphqlconnect.Mount(mux, "/graphql/reviews", server,
    reviewsv1graphql.ReviewServiceSubgraph)
```

これで、次の field を持つ subgraph が、同じ Go のプロセスの中で動く。

```graphql
type Query {
  review(id: ID!): Review
}
```

全体は、ビルド時と実行時の 2 つに分かれる。

```mermaid
flowchart LR
  subgraph build["ビルド時"]
    direction LR
    proto["proto と<br/>アノテーション"] --> plugin["Go 製の plugin"]
    plugin --> ir["変換結果<br/>（Go に埋め込み）"]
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
```

*図 1: 全体像。runtime は、変換結果を読んで GraphQL のリクエストを実行する Go のライブラリである。plugin がビルド時に作った変換結果を、runtime が mount のとき（起動時）に読み込む。実行時の箱は、Go のプロセス 1 つである。*

この設計の要点は 4 つである。

- GraphQL 用のコード（resolver、型の変換、まとめて取得するための仕組み）を、誰も手で書かない。
- RPC の実装と interceptor は、Connect で呼ばれたときと同じに動く。
- proto の service 1 つが、1 つの subgraph になる。
- 誤りは、ほぼすべてコード生成の時点で分かる。

## 2. ツールが受け持つのは、subgraph を作るところまで

### 達成したいこと

各サービスのチームが、proto と connect-go v2 の server だけを持てば、その server が Federation の subgraph になる。スキーマの更新は、そのサービスのデプロイだけで完結する。

背景は、サービスが多数あるマイクロサービスの環境である。Go の Connect server を呼ぶ GraphQL の resolver を、サービスごとに手で書くことを無くしたい。

### 責務の境界

このツールの責務は、proto から Federation の仕様に合った subgraph を作るところまでである。満たすのは、subgraph の仕様が求める 3 つ（スキーマを返す field、entity を解決する field、Federation のバージョンの宣言）だけである。

gateway は、複数の subgraph を 1 つの GraphQL の API にまとめる側を指す。Router と、スキーマのレジストリを含む。スキーマをレジストリに出す経路、composition（複数の subgraph のスキーマを 1 つに合成すること）の検査、スキーマのファイル出力は、gateway を組む側の話であり、このツールは扱わない。

```mermaid
flowchart LR
  subgraph tool["このツールの範囲"]
    direction LR
    a["proto"] --> b["subgraph<br/>（仕様に合う）"]
  end
  subgraph gw["gateway を組む側の範囲"]
    direction LR
    c["スキーマの登録"] --> d["composition"]
    d --> e["Router"]
  end
  b -.->|"スキーマを返す"| c
```

*図 2: 責務の境界。ツールは subgraph を作り、問い合わせにスキーマを返せる状態にするところまでを受け持つ。スキーマを集めて登録するのは、gateway を組む側である。*

### 設計の原則

- **手書きの口を作らない。** GraphQL での見え方は、proto の定義とアノテーションだけで決まる。アノテーションで表せない field は、RPC を足してアノテーションで表す。
- **暗黙的な挙動を置かない。** 宣言が足りないときに、名前やほかの宣言から補うことはせず、エラーにする。省略できる項目とその既定値は、[8 章](#8-オプションの一覧) に書いたものに限る。
- **変換の規則は JS 版に合わせる。** JS 版は [proto-graphql-js](https://github.com/proto-graphql/proto-graphql-js) を指す。JS 版と違う点は 1 つだけで、[6 章](#6-型の変換は-js-版の規則に合わせる) に書く。同じ proto から Go 版と JS 版が同じ結果を出すことを確かめるテストの期待値は、仕様としてこの repo に置く。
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

### ビルド時: plugin が変換結果を Go に埋め込む

`buf generate` に、Go 製の protoc plugin を 1 つ足す。plugin は、service 1 つ分の subgraph の「変換結果」を計算し、Go のファイルに埋め込む。変換結果はデータであり、resolver のコードではない。変換ルールは Go で実装する。

| 情報 | 持つ場所 |
|---|---|
| GraphQL の型名、field 名 | 変換結果 |
| nullability、description | 変換結果 |
| field と RPC の対応 | 変換結果 |
| proto の field の型と番号 | Go の descriptor |
| oneof の構成 | Go の descriptor |

変換結果に載せるのは、コメントとルールを解決した結果だけである。proto の構造は、runtime が Go に登録された descriptor から読む。

ビルド時の手順が要る理由は、変換ルールが proto のコメントを使うからである。コメントは、nullability、入力と出力の出し分け、GraphQL の description を決める。一方、Go のコード生成は、Go に埋め込む descriptor からコメントを落とす。実行時に descriptor を読むだけでは、変換ルールを再現できない。

plugin が、import したファイルにある型まで組み立てられる理由は、protoc が、import したファイルのコメントも plugin に渡すからである。

Federation の仕様が求める決まった部分（スキーマを返す field、entity を解決する field）は、変換結果には入れず、runtime が足す。

### 実行時: runtime が RPC を Connect の server 経由で呼ぶ

Go の runtime ライブラリを、service ごとに、path を明示して mount する。runtime は変換結果から GraphQL のスキーマを組み、リクエストを実行する。

```mermaid
sequenceDiagram
  participant R as Router
  participant G as runtime
  participant S as Connect server
  participant I as interceptor
  participant H as RPC の実装
  R->>G: GraphQL のクエリ
  G->>G: 構文と型の検査
  G->>S: RPC を呼ぶ
  S->>I: 登録済みの順に通す
  I->>H: request
  H-->>I: response
  I-->>S: response
  S-->>G: response
  G->>G: field を読む
  G-->>R: GraphQL の結果
```

*図 4: リクエストの流れ。runtime はクエリの構文と型を検査してから RPC を呼ぶ。RPC は Connect の server を通るので、server に登録した interceptor（server の全体で共通）がそのまま動く。*

- **RPC の呼び方**: runtime は、Connect の server が持つ「手続きを名前で呼ぶ」入口を使う。登録済みの interceptor と RPC の実装が、Connect で呼ばれたときと同じに動く。同じ構造の先行例は、REST を Connect の server に足す Connect 公式のライブラリ（vanguard v2）である。
- **ヘッダ**: GraphQL の HTTP リクエストのヘッダは、RPC の呼び出しのリクエストヘッダとして interceptor に渡す。認証の interceptor が、そのまま働く。
- **GraphQL の実行**: parser と validator は既存のライブラリ（gqlparser）を使い、executor は専用に作る。resolver はすべて機械的で、RPC を呼ぶか、proto の message から field を読むかのどちらかだからである。
- **まとめて呼ぶ**: executor を自分で持つので、同じ階層の親をまとめて、1 回の BatchGet 形の RPC で解決できる。BatchGet 形の RPC は、キーの一覧を受け取り、該当するものの一覧を返す RPC を指す。まとめて取得するための別の仕組み（DataLoader など）は要らない。
- **custom scalar の値**: 値の変換は、mount のときに scalar ごとに明示的に登録する。runtime は標準の変換を同梱する（[6 章](#6-型の変換は-js-版の規則に合わせる)）。

Go での使い方は次のとおり（パッケージ名と関数名は仮）。

```go
server := connect.NewServer(interceptors...)
reviewsv1connect.RegisterReviewServiceHandler(server, impl)
connecthttp.Mount(mux, server) // Connect / gRPC / gRPC-Web

// 生成された subgraph の定義を、path を明示して mount する
err := graphqlconnect.Mount(mux, "/graphql/reviews", server,
    reviewsv1graphql.ReviewServiceSubgraph,
    graphqlconnect.WithScalar("DateTime", graphqlconnect.DateTimeISO8601),
)
```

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

宣言 1 件は、4 つの項目を持つ。オプションの名前は [8 章](#8-オプションの一覧) にある。

| 項目 | 語彙 | 意味 |
|---|---|---|
| 親の型 | GraphQL | field を足す先の型 |
| field 名 | GraphQL | できる field の名前 |
| 親からの受け渡し | GraphQL と proto | 親の field の値を request に渡す |
| 戻り値の取り出し | proto | response のどの field を返すか |

親の側は GraphQL の語彙で、RPC の側は proto の語彙で書く。親からの受け渡しでは、渡す元を GraphQL の field 名で、渡す先を proto の field 名で書く。

### 規則

- **GraphQL に出る条件**: 宣言が 1 件以上ある RPC だけが出る。宣言が無い RPC は出ない。
- **引数**: 親からの受け渡しで埋めなかった request の field が、引数になる。親の型が Mutation のときだけ、request の全体を 1 つの入力の引数にする。
- **親の型が Query か Mutation**: 親からの受け渡しは書けない。
- **戻り値**: 既定は response の全体である。取り出す field を書くと、その field が戻り値になる。BatchGet 形の RPC を型の field にする場合だけは別で、下の項目のとおりである。
- **その service に無い型を親の型にする**: 親からの受け渡しが必須である。省くとエラーになる。その型のキーが、受け渡しの渡す元から決まるからである。
- **BatchGet 形の RPC を型の field にする**: キーの一覧の field を、親の field に結ぶ。渡す先の field は、BatchGet 形の RPC の宣言と、親からの受け渡しの両方に書く。2 つが違うとエラーになる。runtime は、同じ階層の親をまとめて 1 回で呼び、結果をキーで照合して親ごとに分ける。
- **BatchGet 形の RPC を型の field にしたときの戻り値**: 結果の一覧から、キーで照合したものである。戻り値の取り出しは書けず、書くとエラーになる。
- **1 つのキーに複数件を返す BatchGet 形の RPC**: 型の field に使える。field は list になる。1 つのキーに 1 件を返す RPC なら、field は単一の値になる。
- **キーに合う結果が無い親**: 単一の値の field は null を返し、list の field は空の list を返す。JS 版の runtime と同じ振る舞いである。
- **BatchGet 形の RPC を型の field にしたときの null の可否**: 単一の値の field は、null を許す型になる。list の field は、list も要素も null を許さない型（例: `[Review!]!`）になる。結果の一覧の field に付けた null の可否の指定は、この field の型には関係しない。その指定は、JS 版の規則のとおり、response の message を型として出すときと、戻り値の取り出しでその field を返すときに効く。
- **BatchGet 形でない RPC を型の field にする**: runtime は親ごとに 1 回呼ぶ。親が N 件あれば、RPC も N 回になる。
- **空の request と response**: request が `google.protobuf.Empty` なら引数は無い。response が `google.protobuf.Empty` なら、戻り値は常に真の真偽値になる。自分で定義した field の無い message は、この扱いにならない。
- **streaming の RPC**: 対象外である。宣言を書くとエラーになる。
- **RPC のエラー**: Connect のエラーは、GraphQL のエラーになる。エラーの拡張情報（`extensions`）の `code` に、Connect の code 名が入る。

nullability などの型の変換の規則は、JS 版の既存の規則のままである。例外は、BatchGet 形の RPC を型の field にしたときの null の可否で、上の項目のとおりに決まる。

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

Query の側では、request の field がすべて引数になる。型の側では、利用者の ID は親から渡るので、引数から消える。

## 5. entity は、キーと BatchGet 形の RPC で宣言する

### entity の宣言と解決

entity にする message には、キーを宣言する。キーは単一の field である。その entity を解決する手段は、BatchGet 形の RPC であり、RPC の側に「この RPC が entity を解決する」と宣言する。

```mermaid
sequenceDiagram
  participant R as Router
  participant G as runtime
  participant S as Connect server
  R->>G: 同じ型のキー 3 件
  G->>G: 型ごとにキーを集める
  G->>S: BatchGet（1 回）
  S-->>G: 見つかった entity
  G->>G: キーで照合する
  G-->>R: 3 件（無いものは null）
```

*図 6: entity の解決。Router が、同じ型のキーを 3 件送った場合。RPC は型ごとに 1 回で、型が 2 つあれば 2 回になる。結果は順序に頼らず、キーで照合する。*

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
```

参照の規則は次のとおり。

- 参照先の型名、参照先のキーの field 名、できる field の名前は、すべて必須である。ID の field の名前から、できる field の名前を推定しない。
- 参照にした ID の field は、出力の型には出さない。入力の型は変えない。
- 参照の field は、既定で null を許す。ID がゼロ値なら null を返す。null を許さない指定の field でゼロ値なら、エラーにする。
- 繰り返しの ID は、list になる。
- 自分のキーの field は、参照にできない。

指された型がその service でどう出るかは、ビルド時に決まる。

```mermaid
flowchart TD
  q1{"この service が<br/>解決の RPC を持つ?"}
  q2{"field を<br/>足している?"}
  a["entity として出す"]
  b["キーと足した field"]
  c["キーだけ"]
  q1 -->|"持つ"| a
  q1 -->|"持たない"| q2
  q2 -->|"足している"| b
  q2 -->|"参照だけ"| c
```

*図 7: 指された型の出し方。その service が解決の手段を持つか、field を足しているかで決まる。参照と field の追加の両方がある型は、「キーと足した field」になる。*

| service の状況 | 型の出し方 | 解決のしかた |
|---|---|---|
| 解決の RPC を持つ | entity（全部の field） | BatchGet 形の RPC |
| 持たず、field を足している | キーと足した field | Router が送ったキーを親にする |
| 持たず、参照するだけ | キーだけ | 参照の field がキーを返すだけ |

3 つ目の場合、その service は、指された型をキーから引く手段を持たない。参照の field は、キーだけを持つ値を返す。Router は、その型の残りの field を、その型を持つ subgraph から取る。

キーの型は、値を渡す側の proto の field の型から決まる。同じ型を指す場所どうしで、キーの名前や型が食い違うと、エラーになる。

### 共有の型は、明示したときだけ共有できる

Federation では、同じ名前の型を複数の subgraph が定義するには、その型に「共有できる」という指定が要る。複数の service が使う共有の message は、その message に「共有できる」と明示する。自動では付けない。別の概念なのに名前が同じ型が、エラーにならずに 1 つの型にまとめられるのを防ぐためである。

### 制約

- **entity を解決する RPC は、1 つのキーに 1 件を返すものに限る。** 1 つのキーに複数件を返す BatchGet 形の RPC を指定すると、エラーになる。
- **entity の解決には BatchGet 形の RPC が必須である。** 1 件ずつ取る RPC しか無い service は、BatchGet 形の RPC を足す必要がある。
- **entity を返せる service は 1 つである。** キーを持つ message を、その解決の RPC を持たない service が返すと、エラーになる。
- **複合キーは扱わない。**

## 6. 型の変換は JS 版の規則に合わせる

- **subgraph に入る型は、到達できる型だけである。** 起点は、その service の宣言の引数と戻り値、その service が解決する entity である。JS 版は proto のファイルにある message をすべて型にするので、ここは JS 版と違う。
- **すべての message を、同じ規則で変換する。** 第三者の message も、指定が無ければ通常の型になる。scalar にしたいときは、plugin の引数で指定する。
- **名前がぶつかるが別の概念である型は、既存のオプションで名前を上書きする。**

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

enum、message、oneof の変換も、JS 版の規則（[型の対応の文書](https://github.com/proto-graphql/proto-graphql-js/tree/main/docs/type-mapping)）のままである。

`Int` に対応する型の値が、`Int` の範囲（2147483647 まで）を超えた場合は、その field が実行時のエラーになる。範囲を超えうるのは、uint32、fixed32、uint32 の wrapper の型（`UInt32Value`）である。JS の GraphQL の実装（graphql-js）が、範囲を超えた `Int` の値をエラーにするのと同じ振る舞いである。

custom scalar（`Int64`、`Byte`、`DateTime` など）の値の変換は、mount のときに scalar ごとに登録する。JS 版が scalar の実装を利用者に登録させるのと、同じ構造である。runtime は、次の標準の変換を同梱する。

| scalar | 標準の変換 |
|---|---|
| `Int64` | 10 進の文字列 |
| `Byte` | base64 の文字列 |
| `DateTime` | ISO 8601 の文字列 |

標準の変換の細かい書式（base64 の種類、日時の精度とタイムゾーン）は、まだ決まっていない。

## 7. 誤りは、ほぼすべてコード生成の時点で分かる

subgraph の範囲が、service のファイルとその import で閉じるので、plugin は subgraph の全体を検査できる。

```mermaid
flowchart LR
  g["コード生成"] --> m["mount（起動時）"]
  m --> r["リクエストの実行"]
  g -.- gn["オプションの誤り<br/>subgraph の矛盾"]
  m -.- mn["登録と<br/>バージョンの不一致"]
```

*図 8: 誤りを検出する場所。設計上の誤りはコード生成で止まり、起動時に残るのは配線の誤りだけである。リクエストの実行で起きるのは、RPC のエラーや、値が型の範囲を超えた場合のように、データに依るものだけである。*

**コード生成で分かる誤り（オプション 1 つを見れば分かるもの）**

- オプションが指す proto の field が無い、または型が合わない
- 複合キー
- 参照の必須の項目が欠けている
- 親の型が Query か Mutation なのに、親からの受け渡しがある
- streaming の RPC に、宣言がある
- BatchGet 形の RPC の宣言に、必須の項目が欠けている
- entity を解決する RPC が BatchGet 形でない、または照合に使うキーの field が entity のキーの field と違う
- BatchGet 形の RPC を型の field にする宣言で、渡す先の field がキーの一覧の field と違う
- BatchGet 形の RPC を型の field にする宣言に、親からの受け渡しが無い、または戻り値の取り出しがある
- 1 つのキーに複数件を返す BatchGet 形の RPC を、entity を解決する RPC に指定している

**コード生成で分かる誤り（service 1 つ分の subgraph を組み立てて分かるもの）**

- 別の message が、同じ GraphQL の型名になる
- 同じ親の型に、同じ名前の field が 2 つできる
- キーを持つ message が出力の型として出るのに、解決の RPC が無い、または 2 つ以上ある
- 参照先がその service の型なのに、entity でない、またはキーが合わない
- 親の型がその service の型なのに、渡す元の field が無い、または型が合わない
- その service に無い型を親の型にしているのに、親からの受け渡しが無い
- その service に無い型を指す場所どうしで、キーの名前や型が食い違う

**mount で分かる誤り**

- 変換結果の service が、server に登録されていない
- 変換結果と runtime のバージョンが合わない
- subgraph が使っている scalar の値の変換が、登録されていない

## 8. オプションの一覧

`graphql/schema.proto` への変更の案である。field の番号は案である。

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
   GraphqlRpcBatchOptions batch = 5;
+  repeated GraphqlRpcResolver resolvers = 6;
+  GraphqlRpcFederationOptions federation = 10;
 }

+message GraphqlRpcResolver {
+  string parent = 1;          // "Query"、"Mutation"、または GraphQL の型名
+  string field = 2;           // GraphQL の field 名。省略すると RPC 名の camelCase
+  repeated GraphqlRpcBinding bindings = 3;
+  string response_field = 4;  // response のうち戻り値にする field。省略すると全体
+}

+message GraphqlRpcBinding {
+  string request_field = 1;   // proto の field 名
+  string parent_field = 2;    // 親の GraphQL の field 名
+}

+message GraphqlRpcFederationOptions {
+  bool entity_resolver = 1;   // batch を宣言した RPC を entity の解決手段にする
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
| entity を解決する RPC | `(graphql.rpc).federation.entity_resolver` |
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
| `resolvers.response_field` | response の全体（BatchGet 形の field では書けない） |
| `resolvers.bindings` | 無し（すべて引数になる） |
| 参照の field の nullability | null を許す |

`resolvers.bindings` を省略できるのは、親の型が Query・Mutation・その service の型のときである。その service に無い型を親の型にする宣言と、BatchGet 形の RPC を型の field にする宣言では、省略できない。

そのほかの注意点は次のとおり。

- plugin の引数は 2 つある。`scalar=<proto の型>=<GraphQL の型>` は scalar の対応を上書きする（JS 版と同じ）。`shareable=<message の完全修飾名>` は、proto を編集できない message を、共有できる型にする。
- 置き換える `operation`・`name`・`expose_field` は、experimental として着地済みである。JS 版の main には、これらを使うコードは無い。使っているのは未マージの PR（[proto-graphql-js#541](https://github.com/proto-graphql/proto-graphql-js/pull/541)）で、その PR は作り直しになる。この repo の外に利用者がいるかは、確かめていない。
- `batch.key_field` と `batch.entity_field` は、今の定義では、該当する field が 1 つだけなら省略でき、ツールが推論する。この推論をやめる。JS 版のマージ済みの plugin（protoc-gen-dataloader）はこの推論を実装しているので、その振る舞いも変えることになる。

## 9. 扱わないものと、まだ決まっていないもの

**扱わないもの**

- スキーマのファイル出力、レジストリへの経路、composition の検査
- streaming の RPC（Subscription）
- 複合キー
- 1 つの entity を、複数の service が返す形
- Federation のそのほかの directive（別の subgraph の field を要求する、上書きする、など）

**まだ決まっていないもの**

| 項目 | 決まると進むこと |
|---|---|
| Go 版を置く repo と名前 | 実装の開始 |
| Go のパッケージ名と関数名 | mount の入口の確定 |
| 変換結果の形式 | plugin と runtime の実装 |
| 宣言する Federation のバージョン | スキーマの先頭の宣言 |
| 標準の変換の細かい書式 | scalar の値の変換の実装 |
| JS 版との適合テストの形 | 2 つの実装のずれの検査 |

適合テストは、同じ proto から、Go 版と JS 版が同じスキーマと同じ実行結果を出すことを確かめるテストを指す。

実行時の性能は、測っていない。

## 付録 A. 通しの例

reviews の service が Review を持ち、users の service（別の subgraph）が User を持つ例である。

```proto
syntax = "proto3";

package reviews.v1;

import "graphql/schema.proto";

message Review {
  option (graphql.object_type).federation = { key: ["id"] };

  string id = 1 [(graphql.field).id = true];
  string body = 2;
  // users の service が持つ User への参照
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

message BatchGetReviewsRequest {
  repeated string ids = 1;
}

message BatchGetReviewsResponse {
  repeated Review reviews = 1;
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
  // Query.review
  rpc GetReview(GetReviewRequest) returns (GetReviewResponse) {
    option (graphql.rpc) = {
      resolvers: [{ parent: "Query", field: "review", response_field: "review" }]
    };
  }

  // Review の entity を解決する
  rpc BatchGetReviews(BatchGetReviewsRequest) returns (BatchGetReviewsResponse) {
    option (graphql.rpc) = {
      batch: { key_field: "ids", entity_field: "reviews", entity_key: "id" }
      federation: { entity_resolver: true }
    };
  }

  // Mutation.createReview
  rpc CreateReview(CreateReviewRequest) returns (CreateReviewResponse) {
    option (graphql.rpc) = { resolvers: [{ parent: "Mutation" }] };
  }

  // Query.reviewsByUser と User.reviews の両方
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

この service から出る subgraph のスキーマは、次のようになる。実装がまだ無いので、これは例示である。nullability と型名は、JS 版の既定の規則に沿って書いた。Federation の仕様が求める field と型（スキーマを返す field、entity を解決する field など）は、runtime が足すので省いてある。

```graphql
# Federation のバージョンは未定
extend schema
  @link(url: "https://specs.apollo.dev/federation/v2.x", import: ["@key"])

type Query {
  review(id: ID!): Review
  reviewsByUser(userId: ID!, pageSize: Int): [Review!]
}

type Mutation {
  createReview(input: CreateReviewRequestInput!): CreateReviewResponse!
}

type Review @key(fields: "id") {
  id: ID!
  body: String!
  author: User
}

# users の service が持つ型。この subgraph は、キーと、足した field だけを持つ
type User @key(fields: "id") {
  id: ID!
  reviews(pageSize: Int): [Review!]
}

input CreateReviewRequestInput {
  body: String!
  authorId: ID!
}

type CreateReviewResponse {
  review: Review
}
```

`User` のキーの型が `ID` になるのは、値を渡す 2 つの field（`author_id` と `user_id`）の両方に、ID の指定があるからである。片方だけに指定があると、キーの型が食い違い、コード生成のエラーになる。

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
| subgraph の仕様が求めるもの | [Apollo の subgraph の仕様](https://www.apollographql.com/docs/graphos/schema-design/federated-schemas/reference/subgraph-spec) |

## 付録 C. 判断の経緯

採らなかった案とその理由は、[decision-log.md](./decision-log.md) にある。
