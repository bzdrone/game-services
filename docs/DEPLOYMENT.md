# Deployment contract

What the Game Services API needs from whoever hosts it. This repository holds the code and this contract; it holds no infrastructure code, account details or deployment configuration.

Status: covers the guest login [first slice](../services/login/first-slice.md). Project Hosting deployed a development environment from this contract on 2026-12-10; see the [first slice](../services/login/first-slice.md) for test results. Values marked *suggested* are starting points for the host to decide.

## Who owns what

| Where | Owns |
|---|---|
| Game Services (this repository) | Service code, the build, and this contract. Changes to the contract are listed here before they are needed |
| Project Hosting, reusable modules | A Terraform module for a Lambda function behind an HTTP API, written without account details |
| Project Hosting, private configuration | The deployment: Terraform state, the account, the DynamoDB table, key parameters, static files, throttle settings, the budget cutoff, and reviewed applies |

Game Services does not apply infrastructure changes. A service release that needs a new route, setting, permission or resource says so in this contract, and Project Hosting updates the deployment before that release goes out.

## Build artifact

- One binary, `bootstrap`, for Linux on arm64, built from `./cmd/api`:

  ```
  GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -tags lambda.norpc -trimpath -ldflags "-s -w" -o out/lambda/bootstrap ./cmd/api
  ```

- Zipped with `bootstrap` at the root of the zip and its executable flag set. A zip made on Windows loses the flag; `build-lambda-zip` from `aws-lambda-go` sets it.
- Built from a named commit, so every deployment can be traced to its source. How the zip reaches the deployment (a file path, a release download, or a pipeline) is still open.

## Lambda function

| Setting | Value |
|---|---|
| Runtime | `provided.al2023` (OS-only), handler `bootstrap` |
| Architecture | `arm64` |
| Memory | 128 MB (*suggested*; raise if cold starts are slow, since CPU scales with memory) |
| Timeout | 10 seconds (*suggested*) |
| Network | No VPC |
| Logs | Its own CloudWatch log group, created by the deployment, 7-day retention. Logs carry IP addresses, never tokens |

Environment variables, all required. The function refuses to start without them:

| Variable | Meaning |
|---|---|
| `TABLE_NAME` | The DynamoDB table |
| `ISSUER` | The HTTPS base URL that serves the `.well-known` files. Must match the JWT authorizer's issuer exactly |
| `SIGNING_KEY_ID` | The key ID (`kid`) put in access tokens and published in the JWKS |
| `SIGNING_KEY_PARAM` | Name of the SSM parameter holding the RSA private key |
| `MAC_KEY_PARAM` | Name of the SSM parameter holding the HMAC key |
| `POW_DIFFICULTY` | Proof-of-work difficulty in leading zero bits, 0–32. Raising it during an attack needs only a configuration change |

## DynamoDB table

- On-demand billing.
- Partition key `pk` (string), sort key `sk` (string). No indexes, no TTL, no streams.
- The table name is the host's choice and reaches the function through `TABLE_NAME`.
- Backups and deletion protection are the host's choice. The data is player identities: losing it signs every guest out for good.

## Permissions

The function's role needs only:

- **DynamoDB, on this table only:** `GetItem`, `PutItem`, `UpdateItem`, `Query`, `BatchWriteItem`. Creating a player uses `TransactWriteItems`, which is authorized by `PutItem` on each item.
- **SSM:** `ssm:GetParameter` on the two key parameters only. The parameters use the AWS-managed key, which should need no separate KMS permission; confirm on the first apply.
- **Logs:** writing to its own log group.

## Key parameters

Two SSM Parameter Store SecureStrings, using the AWS-managed key (no monthly charge):

| Parameter | Contents |
|---|---|
| Signing key | RSA private key, 2048 bits or more, PKCS#8 PEM |
| HMAC key | At least 32 random bytes, standard base64. Signs refresh tokens and proof-of-work challenges |

- Created once by an operator, outside Terraform, so the private keys never enter Terraform state. Terraform refers to the parameter names only.
- Replacing the HMAC key signs out every player, since their refresh tokens stop verifying. Replacing the signing key needs the rotation steps in the [first slice](../services/login/first-slice.md#tokens).
- `gskeys` in this repository does this. It generates both keys in memory, stores them as SecureStrings, reads the signing key back to check it, and writes the two `.well-known` files from the public key. Private keys are never written to disk or printed, and existing parameters are never replaced. Without `-yes` it only prints what it would do:

  ```
  go run ./cmd/gskeys create -issuer <issuer> -key-id <kid> \
    -signing-key-param <name> -mac-key-param <name> \
    -profile <profile> -region <region> -tag Project=... -tag Service=... \
    -out out/well-known/<kid> [-yes]
  ```

  `gskeys files` rebuilds the two files from the stored signing key and changes nothing in AWS. The operator needs `ssm:GetParameter` and `ssm:PutParameter` on the two parameters, plus `ssm:AddTagsToResource` when tagging.

## HTTP API

API Gateway HTTP API, payload format 2.0, one stage.

| Route | JWT authorizer |
|---|---|
| `GET /v1/challenges` | no |
| `POST /v1/players` | no |
| `POST /v1/sessions` | no |
| `GET /v1/me` | yes |
| `PUT /v1/me/display-name` | yes |
| `DELETE /v1/me` | yes |

- Only these routes. No `$default` or catch-all route, so unknown paths are rejected by API Gateway without invoking the function.
- **JWT authorizer:** identity source the `Authorization` header; issuer `ISSUER`; audience `game-services`.
- **Throttling** (*suggested* for a development deployment; set from the worst-case cost formula in the [first slice](../services/login/first-slice.md#worst-case-cost)):

  | Scope | Rate per second | Burst |
  |---|---|---|
  | Stage default | 10 | 20 |
  | `GET /v1/challenges` | 2 | 5 |
  | `POST /v1/players` | 1 | 2 |
  | `POST /v1/sessions` | 5 | 10 |

- No CORS: clients are games, not web pages.

## Static files

At `ISSUER`, over HTTPS, as `application/json`:

- `/.well-known/openid-configuration`, naming the issuer and `jwks_uri`
- `/.well-known/jwks.json`, holding the public key with its `kid`

Served from S3 behind CloudFront, so reading them never invokes the function. API Gateway's authorizer fetches them to check tokens, and also when the authorizer is created: the files must be served before the deployment that creates it. So the keys and these files come before the API's routes, not after. The issuer URL is permanent for the life of the tokens and keys: changing it signs everyone out. Whether it uses a custom domain or CloudFront's default domain is still open.

## Budget cutoff

The account's budget cutoff turns the API off by throttling the stage to zero and setting the function's reserved concurrency to 0 (proposed in [Leaderboards](../services/leaderboards/README.md#budget-cutoff-proposed)). The deployment's Terraform must ignore changes to those two settings, or a routine apply would turn the API back on. Turning it back on is an explicit, approved action.

## Idle cost

With no traffic: table storage and logs only. No KMS customer keys, Secrets Manager secrets, NAT gateways, load balancers, provisioned concurrency or always-on instances.

## Open questions

- How the build reaches the deployment: a local file path, a release download, or a pipeline.
- The issuer domain for real players: custom domain or CloudFront's default. The development deployment uses CloudFront's default.
- Whether throttled and authorizer-rejected requests are billed. On the development deployment, rejected requests never invoked the function, and API Gateway counted the `401`s as requests but not the `404`s for unknown routes. The bill has not been checked.
