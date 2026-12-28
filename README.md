# agy-slot

Antigravity CLI(`agy`)와 Antigravity 데스크톱 앱의 계정 세션을 **OS 키링**에 안전하게 보관하고 전환하는 로컬 도구입니다.

- 비밀값을 디스크 평문, argv, 환경변수, 로그에 남기지 않습니다.
- macOS Keychain과 Linux Secret Service를 우선 사용합니다.
- OS 키링이 없는 헤드리스 환경에서는 명시적 `file` 백엔드(AES-GCM 암호화)를 선택할 수 있습니다.
- 수동 전환이 기본이며, 자동 전환은 명시적으로 켜야 합니다.
- Google 내부 quota API, 프록시, 토큰 릴레이를 사용하지 않습니다. 할당량은 공식 `agy usage`만 실행합니다.
- 모든 전환은 잠금, 스냅샷, 읽기 검증, 실패 시 롤백, 감사 로그를 거칩니다.

> 비공식 도구이며 Google과 제휴하지 않습니다. 본인이 소유한 계정 사이의 전환 용도로만 사용하세요. 여러 계정의 자동 순환은 Google 약관·정책상 회색지대이며 계정 정지 위험이 있습니다.

## 요구 사항

- Go 1.24 이상 (빌드 시)
- 공식 `agy` CLI
- macOS: Keychain(`/usr/bin/security`)
- Linux 데스크톱: `secret-tool` (libsecret) 권장. 없으면 `file` 백엔드 사용
- Linux 서비스: systemd user
- Windows: 현재 파일 백엔드와 CLI만 지원하며 Credential Manager 어댑터는 미구현입니다

## 빌드

```sh
cd agy-slot
go test ./...
go build -o bin/agy-slot ./
```

Go가 PATH에 없는 환경에서는 절대경로를 쓰면 됩니다.

```sh
/path/to/go test ./...
/path/to/go build -o bin/agy-slot ./
```

크로스 컴파일은 표준 Go 환경변수로 합니다.

```sh
GOOS=darwin GOARCH=arm64 go build -o dist/agy-slot-darwin-arm64 ./
GOOS=linux  GOARCH=amd64 go build -o dist/agy-slot-linux-amd64 ./
GOOS=windows GOARCH=amd64 go build -o dist/agy-slot-windows-amd64.exe ./
```

## 백엔드 선택

`AGY_SLOT_BACKEND` 환경변수로 선택합니다.

| 값 | 라이브 로그인 슬롯 | 스냅샷 보관 |
|---|---|---|
| `auto` (기본) | 가능하면 OS 키링, 아니면 파일 | 가능하면 OS 키링, 아니면 암호화 파일 |
| `keyring` | OS 키링 강제 | OS 키링 강제 |
| `file` | `~/.gemini/antigravity-cli/antigravity-oauth-token` | AES-GCM 암호화 파일 |

`file` 백엔드는 OS 키링보다 보안 등급이 낮습니다. 헤드리스 서버에서는 `agy` 자체가 평문 토큰 파일을 쓰는 경우가 많으므로 한계를 문서화하고 사용합니다.

## 주요 명령

```text
agy-slot status [-q] [--json]
agy-slot doctor [--json]
agy-slot list [--json]

agy-slot login NAME [--no-browser]
agy-slot save NAME
agy-slot use NAME [--dry-run] [--restart-app] [--hold HOURS] [--discard-current] [--no-reload-runtime]
agy-slot next [--dry-run] [--restart-app] [--hold HOURS] [--discard-current] [--no-reload-runtime]
agy-slot reload [--dry-run]
agy-slot remove NAME --yes
agy-slot rename OLD NEW
agy-slot order [--show | NAME...]
agy-slot move NAME POSITION

agy-slot usage [--all] [--json]
agy-slot hold [HOURS] [--account NAME]
agy-slot resume

agy-slot watch [--once] [--interval MIN] [--threshold PCT] [--auto]
agy-slot service [status|on|off|restart]
agy-slot guard [status|on|off]
agy-slot interval [MIN]
agy-slot threshold [PCT]
agy-slot holdtime [HOURS]
agy-slot audit [-n N]
```

### 기본 흐름

```sh
# 1. 라이브 로그인을 건드리지 않고 격리 HOME에서 첫 계정 로그인
agy-slot login work

# 2. 두 번째 계정도 격리 HOME에서 로그인
agy-slot login personal

# 3. 목록 확인
agy-slot list

# 4. 수동 전환
agy-slot use work

# 5. 자동 감시는 기본 꺼짐. 필요할 때만 켭니다.
agy-slot service on
```

### 격리 로그인

`agy-slot login NAME`은 임시 HOME에서 공식 `agy login`만 실행하고 토큰과 계정 범위 정보만 스냅샷으로 저장합니다. 라이브 로그인, 키링, `.gemini`의 대화·설정·프로젝트 상태는 건드리지 않습니다. 헤드리스 서버에서는 `--no-browser`를 붙여 브라우저 대신 URL과 코드 입력 흐름을 사용합니다.

```sh
agy-slot login work --no-browser
```

로그인 토큰은 계정별로 저장되지만 `~/.gemini/antigravity-cli/conversations`, `brain`, `settings.json`은 계정별로 복제하지 않고 공유합니다. 계정을 바꿔도 작업 환경과 대화 목록이 갈라지지 않습니다.

### 실행 중 세션 reload

전환이 성공하면 기본으로 `agy server`와 Paseo Antigravity 에이전트를 안전하게 reload합니다(`reload_runtime=true`).

- `agy server`가 실행 중이 아니면 아무것도 하지 않습니다.
- 실행 중이어도 활성 turn이 0으로 확인될 때만 `agy server restart --force`를 실행합니다. 활성 turn이 있거나 상태를 판단할 수 없으면 건드리지 않습니다.
- Paseo는 `paseo ls --json`에서 `provider=antigravity`인 idle 에이전트만 `paseo agent reload`합니다. 실행 중인 에이전트는 건너뜁니다.
- Paseo 바이너리 위치는 `AGY_SLOT_PASEO`로 지정할 수 있습니다.
- 전환 후 직접 실행하려면 `agy-slot reload`를 사용합니다.

```sh
agy-slot reload --dry-run
agy-slot reload
```

`use`는 데스크톱 앱이 실행 중이면 기본적으로 거부합니다. 앱을 재시작해도 될 때만 `--restart-app`을 붙입니다.

```sh
agy-slot use personal --restart-app
```

현재 로그인이 저장되지 않은 계정이면 `use`는 거부합니다(전환하면 그 로그인을 되돌릴 수 없기 때문). 먼저 `agy-slot save NAME`으로 저장하거나, 버려도 될 때만 `--discard-current`를 붙입니다.

`use`는 다음 경우에도 아무것도 바꾸지 않고 중단합니다.

- 현재 라이브 슬롯을 읽을 수 없을 때(키링 잠김, D-Bus 없음 등). 읽기 실패를 "로그인 없음"으로 취급하지 않습니다.
- 현재 계정의 최신 토큰을 vault에 다시 저장하지 못했을 때.
- 실행 중인 프로세스 목록을 확인할 수 없을 때.
- 스냅샷 안의 토큰이 대상 계정의 것이 아닐 때.

계정 이름은 영문·숫자로 시작하고 `A-Z a-z 0-9 . _ @ + -`만 쓸 수 있습니다(최대 64자).

실행 중인 터미널 `agy`는 종료하지 않습니다. 그 세션은 이전 계정으로 계속 동작하며, 끝난 뒤 `agy -c`로 다시 열면 새 계정으로 이어집니다. 전환 시 이전 agy 프로세스가 있으면 짧은 수명의 guardian이 키링 슬롯을 보정합니다.

## 자동 전환

기본 설정은 `auto_switch=false`입니다. 자동 전환을 켜려면 설정 파일의 `auto_switch`를 true로 바꾸거나 일회성으로 `watch --auto`를 실행합니다.

```sh
agy-slot threshold 5      # 남은 한도 5% 이하에서 전환
agy-slot interval 10      # 10분마다 확인
agy-slot holdtime 1       # 수동 전환 계정을 1시간 고정
```

자동 전환은 항상 같은 관문을 순서대로 통과해야 실행됩니다: 고정(hold) 없음 → `auto_switch` 켜짐 → 전환 가능한 계정 존재 → 시간당 전환 한도(`max_switches_per_hour`) 미만. 로그인 만료로 인한 전환도 같은 관문을 거칩니다. 판단할 수 없는 상황(알 수 없는 `agy usage` 출력, 0이 아닌 종료 코드, 시간 초과, 읽을 수 없는 hold/감사 로그)에서는 전환하지 않습니다. 한도는 감사 로그와 `watch_state.json` 두 곳의 기록 중 큰 값으로 계산하므로 한쪽을 지워도 초기화되지 않습니다.

`watch --threshold 0`처럼 0도 일회성 값으로 지정할 수 있습니다.

권장 시작값은 `threshold 0`, `interval 5`, `max_switches_per_hour 2`입니다. 자동 전환은 계정 정지 위험을 이해한 개인 계정에만 사용하세요.

## macOS Keychain 동작

- 라이브 슬롯: `service=gemini`, account `antigravity-unified` 우선, 없으면 `antigravity`
- 스냅샷: `service=agy-slot-vault`
- 쓰기는 `/usr/bin/security -i` 표준입력으로만 수행하며 비밀값을 argv에 넣지 않습니다.
- `security -i`는 한 줄을 4096바이트 버퍼로 읽습니다. agy-slot은 명령 한 줄을 4000바이트 이하로 제한하고(스냅샷은 2400바이트 청크로 분할), 따옴표가 필요한 문자가 하나라도 있으면 쓰기를 거부합니다. 인코딩된 라이브 토큰이 이 한도를 넘으면 전환은 오류로 중단되고 이전 로그인이 유지됩니다.
- `security -i`의 출력은 오류 메시지에 포함하지 않습니다(명령 줄 일부가 되비칠 수 있음). 대신 모든 쓰기를 다시 읽어 검증합니다.
- SSH 세션에서는 Keychain이 잠겨 있을 수 있으므로 GUI 터미널에서 실행합니다.
- agy의 go-keyring 값 형식(`go-keyring-base64:`)을 보존합니다.

## Linux 동작

- 데스크톱: `secret-tool lookup/store/clear service gemini username antigravity`
- `secret-tool`이 종료 코드 1과 함께 오류 메시지를 내면(D-Bus 세션 없음, 컬렉션 잠김) "항목 없음"이 아니라 오류로 처리합니다.
- `AGY_SLOT_BACKEND`에 알 수 없는 값을 주면 다른 백엔드로 넘어가지 않고 오류로 끝납니다. `keyring`을 지정했는데 키링을 쓸 수 없어도 오류입니다.
- `service on`은 실행 시점의 `AGY_SLOT_*` 환경변수(백엔드·경로, 비밀값 아님)를 유닛에 기록해 서비스가 CLI와 같은 백엔드를 쓰게 합니다.
- 스냅샷: `secret-tool`의 `service=agy-slot-vault account=<key>`
- 헤드리스: `AGY_SLOT_BACKEND=file` 권장. 마스터 키는 `~/.local/share/agy-slot/master.key` (0600), 스냅샷은 AES-GCM 암호문입니다.
- 자동 감시 서비스는 `~/.config/systemd/user/agy-slot-watch.service`를 생성합니다.

## 데이터 위치

```text
~/.local/share/agy-slot/
  accounts.json       계정 메타데이터 (비밀값 없음)
  config.json         설정
  watch_state.json    감시 상태
  hold.json           고정 상태
  audit.jsonl         감사 로그 (비밀값 없음)
  .lock               전환 잠금
  vault/              file 백엔드의 암호화 스냅샷
  master.key          file 백엔드 마스터 키 (0600)
  guardian.log        guardian 로그
```

OS 키링 백엔드에서는 `vault/`와 `master.key`를 사용하지 않습니다.

`master.key`는 한 번 만들어지면 교체하지 않습니다. 파일이 손상되면(32바이트가 아님) 새 키를 만들지 않고 오류로 중단합니다. 새 키로 덮어쓰면 기존 스냅샷을 모두 읽을 수 없게 되기 때문입니다.

## 종료 코드

| 코드 | 의미 |
|---|---|
| 0 | 성공 |
| 1 | 작업 실패 (원인은 stderr) |
| 2 | 명령줄 오류. 아무것도 변경하지 않음 |

## 보안 원칙

1. 비밀값은 OS 키링 또는 암호화 파일에만 저장합니다.
2. 외부 명령은 고정 경로와 인자 배열로 실행하며 shell을 사용하지 않습니다.
3. 전환과 모든 메타데이터 변경은 프로세스 간 잠금(Unix `flock`, Windows `LockFileEx`)으로 직렬화하고, 실패 시 이전 슬롯으로 롤백합니다. 롤백도 다시 읽어 검증하며, 롤백이 실패하면 `ROLLBACK FAILED`로 명확히 보고합니다.
4. 읽기 검증은 이메일과 토큰 전체가 스냅샷과 일치하는지 확인합니다.
5. 감사 로그에는 계정 별칭, 시각, 결과, 사유만 남기고 토큰은 남기지 않습니다.
6. 텔레메트리와 자동 업데이트 확인은 없습니다.

상세 위협 모델은 `docs/threat-model.md`, 구조는 `docs/architecture.md`를 보세요.

## 알려진 한계

- Windows는 Credential Manager, 프로세스 탐지, 서비스 어댑터가 아직 없습니다.
- Linux 헤드리스의 `file` 백엔드는 OS 키링보다 약합니다.
- `agy usage` 출력 형식과 키링 저장 방식이 바뀌면 호환성 수정이 필요합니다.
- 자동 전환은 Google 정책상 보증되지 않으며 계정 정지 가능성이 있습니다.
- `agy server restart --force`와 Paseo `agent reload`는 활성 작업이 없는 경우에만 자동 실행합니다. 실행 중인 Paseo 에이전트는 다음 전환 전까지 이전 계정을 유지합니다.
- `agy-slot login`의 격리 HOME은 로그인 전용이며 일상 작업 프로필이 아닙니다. 작업 환경을 계정별로 나누려는 도구가 아닙니다.
- guardian은 `guardian_minutes`(기본 120분)까지만 이전 프로세스의 키링 덮어쓰기를 보정합니다. 라이브 슬롯이 "전환 직전 계정"으로 되돌아간 경우에만 다시 적용하고, 그 밖의 계정(저장 여부 무관)이나 로그아웃은 사용자의 행동으로 보고 종료합니다.
- `auto` 백엔드는 실행할 때마다 키링 사용 가능 여부를 판정합니다. 같은 계정으로 GUI 세션과 SSH 세션을 오가면 서로 다른 vault를 보게 될 수 있으니, 그런 환경에서는 `AGY_SLOT_BACKEND`를 명시하세요.

## 개발

```sh
go test ./...
go vet ./...
```

```sh
go test -race ./...
```

테스트는 가짜 라이브 슬롯, 가짜 `agy`(셸 스크립트), 메모리/파일 vault를 사용해 전환, 롤백, 잠금 경쟁, vault 부분 실패, guardian, 자동 전환 안전장치, CLI 종료 코드를 검증합니다. 실제 로그인·키링·서비스는 건드리지 않습니다.

## 라이선스

MIT. `LICENSE`를 참조하세요.
