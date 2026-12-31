// Runs a temporary script copy with guarded paths and mocked external effects.
// No real Docker, installer, network, service or symlink command is executed.
const assert = require('node:assert/strict');
const { spawnSync } = require('node:child_process');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { test } = require('node:test');

const source = fs.readFileSync(path.join(__dirname, '..', 'manage.sh'), 'utf8').replace(/\r\n/g, '\n');
const bash = process.env.BASH_TEST_EXECUTABLE || 'bash';
const tempRoot = process.env.L4D2_TEST_TMPDIR || os.tmpdir();
const quote = value => "'" + value.replace(/'/g, "'\\''") + "'";
const shellPath = value => value.replace(/\\/g, '/')
  .replace(/^([A-Za-z]):\//, (_, drive) => '/' + drive.toLowerCase() + '/');
const prefix = '9\nn\nTEST_PASSWORD\nTEST_PASSWORD\n\n\n\n';
const legacyKey = 'SYNTHETIC_LEGACY_TEST_KEY';
const mocks = String.raw`
id() { printf '%s\n' "$TEST_UID"; }
clear() { printf 'TRACE_CLEAR\n'; }
print_banner() { :; }
print_menu_item() { printf 'MENU %s %s\n' "$1" "$2"; }
sleep() { MOCK_RETRIES=$((MOCK_RETRIES + 1)); }
create_symlinks() { printf 'MOCK_SYMLINKS\n'; }
install_docker() { printf 'UNEXPECTED_INSTALL\n' >&2; exit 97; }
curl() { printf 'UNEXPECTED_NETWORK\n' >&2; exit 97; }
systemctl() { printf 'UNEXPECTED_SERVICE\n' >&2; exit 97; }
tr() {
    if [[ "$*" == '-dc A-Za-z0-9' ]]; then
        printf 'TEST_RCON_ONLY'
    else
        command tr "$@"
    fi
}
mkdir() {
    local arg
    for arg in "$@"; do
        case "$arg" in
            -p|--|"$BASE_DIR"/*) ;;
            *) printf 'UNEXPECTED_MKDIR %s\n' "$arg" >&2; exit 97 ;;
        esac
    done
    if [[ "$TEST_FAILURE" == init || ( "$TEST_FAILURE" == bind && "$*" == */manager* ) ]]; then
        printf 'MOCK_MKDIR_PERMISSION_DENIED\n' >&2
        return 1
    fi
    command mkdir "$@"
}
cd() {
    if [[ "$TEST_FAILURE" == cd && "$1" == "$BASE_DIR" ]]; then
        printf 'MOCK_CD_PERMISSION_DENIED\n' >&2
        return 1
    fi
    builtin cd "$@"
}
guard_test_leaf() {
    case "$1" in
        "$BASE_DIR"/instances/l4d2/game|"$BASE_DIR"/instances/l4d2/plugins|"$BASE_DIR"/instances/l4d2/manager) ;;
        *) printf 'UNEXPECTED_DELETE %s\n' "$1" >&2; exit 97 ;;
    esac
}
rm() {
    local arg
    for arg in "$@"; do
        case "$arg" in
            -f|--|"$INSTANCE_DIR"/l4d2.conf|"$COMPOSE_FILE"|"$BASE_DIR"/left4dead2) ;;
            *) printf 'UNEXPECTED_RM %s\n' "$arg" >&2; exit 97 ;;
        esac
    done
    command rm "$@"
}
find() {
    guard_test_leaf "$(pwd -P)"
    [[ "$*" == '-P . -xdev -depth -mindepth 1 -delete' ]] || { printf 'UNEXPECTED_FIND\n' >&2; exit 97; }
    if [[ "$TEST_FAILURE" == cleanup_failed && "$PWD" == */plugins ]]; then return 1; fi
    command find "$@"
}
rmdir() {
    [[ "$#" == 2 && "$1" == -- ]] || { printf 'UNEXPECTED_RMDIR\n' >&2; exit 97; }
    [[ "$2" == "$BASE_DIR/instances/l4d2" ]] || guard_test_leaf "$2"
    command rmdir "$@"
}
stat() {
    if [[ "$TEST_FAILURE" == replaced && "$*" == *'/plugins' && -f "$BASE_DIR/instances/l4d2/plugins/mock.txt" ]]; then
        printf '1:1:2000-01-01 00:00:00.000000000 +0000\n'
    else
        command stat "$@"
    fi
}
realpath() {
    if [[ "$TEST_FAILURE" == alias && "$1" == -e && "$3" == */game && -f "$3/mock.txt" ]]; then
        printf '%s/elsewhere\n' "$BASE_DIR"
    else
        command realpath "$@"
    fi
}
read_mountinfo() {
    printf '1 0 8:1 / / rw - ext4 /dev/mock rw\n'
    if [[ "$TEST_FAILURE" == mounted ]]; then
        printf '2 1 8:1 /other %s/game/sub rw - ext4 /dev/mock rw\n' "$BASE_DIR/instances/l4d2"
    elif [[ "$TEST_FAILURE" == mounted_source ]]; then
        printf '2 1 8:1 %s/manager /elsewhere rw - ext4 /dev/mock rw\n' "$BASE_DIR/instances/l4d2"
    elif [[ "$TEST_FAILURE" == docker_netns ]]; then
        printf '2 1 0:4 net:[4026532498] /run/docker/netns/ab01 rw shared:23 - nsfs nsfs rw\n'
        printf '3 1 8:1 %s/game /var/lib/docker/volumes/l4d2_l4d2-1-data/_data rw - ext4 /dev/mock rw\n' "$BASE_DIR/instances/l4d2-1"
    elif [[ "$TEST_FAILURE" == nested_netns ]]; then
        printf '2 1 0:4 net:[4026532498] %s/game/netns rw - nsfs nsfs rw\n' "$BASE_DIR/instances/l4d2"
    elif [[ "$TEST_FAILURE" == invalid_root ]]; then
        printf '2 1 8:1 net:[4026532498] /elsewhere rw - ext4 /dev/mock rw\n'
    elif [[ "$TEST_FAILURE" == malformed_netns ]]; then
        printf '2 1 0:4 net:[invalid] /run/docker/netns/ab01 rw - nsfs nsfs rw\n'
    elif [[ "$TEST_FAILURE" == unreadable_mounts ]]; then
        return 1
    fi
}
# Keep the trace separate from command substitutions and prune's redirected output.
exec 3>&1
docker() {
    local root="$BASE_DIR/instances/l4d2" dir
    [[ "$1" == --version ]] || printf 'DOCKER %s\n' "$*" >&3
    case "$*" in
        --version) printf 'Docker version mock, build mock\n' ;;
        "compose -f $COMPOSE_FILE config --services")
            [[ "$TEST_FAILURE" != config ]] || return 1
            sed -n 's/^  \([^ ]*\):$/\1/p' "$COMPOSE_FILE" ;;
        "compose -f $COMPOSE_FILE config --images "*)
            _get_compose_block "$COMPOSE_FILE" "$6" | sed -n 's/^    image: //p'
            if [[ "$TEST_FAILURE" == ambiguous ]]; then echo extra-image; fi ;;
        'pull '*)
            if [[ "$TEST_FAILURE" == pull && "$2" == registry.example:* ]]; then
                echo MOCK_PULL_FAILED >&2
                return 1
            fi ;;
        'image inspect --format {{.Id}} '*)
            [[ "$TEST_FAILURE" != image_inspect ]] || return 1
            if [[ "$5" == registry.example:* ]]; then echo sha256:second; else echo sha256:first; fi ;;
        'image inspect '*) return 0 ;;
        "compose -f $COMPOSE_FILE up -d --no-deps --no-build --pull never "*)
            [[ "$COMPOSE_REMOVE_ORPHANS" == false && "$PWD" == "$BASE_DIR" ]] || exit 97
            if [[ "$TEST_FAILURE" == up ]]; then echo MOCK_UP_FAILED >&2; return 42; fi
            MOCK_STARTED="$* " ;;
        "compose -f $COMPOSE_FILE ps -q "*)
            if [[ "$TEST_FAILURE" != missing && "$MOCK_STARTED" == *" $6 "* ]]; then echo "id-$6"; fi ;;
        'inspect --format {{.State.Status}} {{.Image}} id-'*)
            if [[ "$TEST_FAILURE" == mismatch ]]; then echo 'running sha256:old'
            elif [[ "$TEST_FAILURE" == exited ]]; then echo 'exited sha256:first'
            elif [[ "$4" == id-l4d2-7-manager ]]; then echo 'running sha256:second'
            else echo 'running sha256:first'; fi ;;
        'exec id-'*' busybox wget -Y off -q -T 2 -O - --post-data= http://127.0.0.1:27020/getVersion')
            if [[ "$TEST_FAILURE" == timeout || ( "$TEST_FAILURE" == startup && -z "$MOCK_RETRIES" ) ||
                  ( "$TEST_FAILURE" == late_startup && "$2" == id-l4d2-1-manager && "$MOCK_RETRIES" -lt 9 ) ]]; then
                printf "wget: can't connect to remote host (127.0.0.1): Connection refused (attempt %d)\n" "$((MOCK_RETRIES + 1))" >&2
                return 1
            fi
            if [[ "$TEST_FAILURE" == invalid_version && "$2" == id-l4d2-7-manager ]]; then echo '{"version":""}'
            else echo '{"version":"v1.0.0"}'; fi ;;
        'image prune -f') [[ "$TEST_FAILURE" != prune ]] ;;
        'context inspect --format '*) printf 'unix:///var/run/docker.sock\n' ;;
        'ps -a --format {{.Names}}')
            if [[ "$TEST_FAILURE" == inventory ]]; then return 1; fi
            if [[ "$TEST_FAILURE" != retry ]]; then printf 'l4d2\nl4d2-manager\n'; fi ;;
        'volume ls --format {{.Name}}')
            if [[ "$TEST_FAILURE" != retry ]]; then printf 'l4d2_l4d2-data\n'; fi
            printf 'l4d2_l4d2-plugins\nl4d2_l4d2-manager-data\n' ;;
        'stop l4d2 l4d2-manager'|'rm -f l4d2 l4d2-manager'|'volume rm l4d2_l4d2-'*)
            printf 'MOCK_REMOVE %s\n' "$*"
            if [[ "$TEST_FAILURE" == container && "$1" == rm ]] ||
                [[ "$TEST_FAILURE" == volume && "$*" == 'volume rm l4d2_l4d2-plugins' ]]; then
                return 1
            fi ;;
        'volume ls -q')
            if [[ "$TEST_FAILURE" == unknown ]]; then return 1; fi
            if [[ "$TEST_FAILURE" == in_use ]]; then printf 'shared\n'; fi ;;
        'ps -aq')
            if [[ "$TEST_FAILURE" == in_use ]]; then printf 'other\n'; fi ;;
        'volume inspect --format '*' l4d2_l4d2-data') printf '%s/game\n' "$root" ;;
        'volume inspect --format '*' l4d2_l4d2-plugins') printf '%s/plugins\n' "$root" ;;
        'volume inspect --format '*' l4d2_l4d2-manager-data')
            if [[ "$TEST_FAILURE" == mismatch ]]; then printf '%s/inconsistent\n' "$root"
            else printf '%s/manager\n' "$root"; fi ;;
        'volume inspect --format '*' shared') printf '%s/plugins\n' "$root" ;;
        'inspect --format '*' other') printf '%s/game\n' "$root" ;;
        'compose up -d'|'compose restart l4d2 l4d2-manager')
            printf 'MOCK_DOCKER_DEPLOY\n'
            for dir in "$root"/{game,plugins,manager}; do
                if [[ -d "$dir" ]]; then printf 'data' > "$dir/mock.txt"; fi
            done
            if [[ "$TEST_FAILURE" == docker ]]; then
                printf 'MOCK_COMPOSE_ORIGINAL_ERROR_EXIT_42\n' >&2
                return 42
            fi ;;
        *) printf 'UNEXPECTED_DOCKER_COMMAND\n' >&2; exit 97 ;;
    esac
}
seed_instance() {
    ensure_dirs
    GAME_PORT=27015 MANAGER_PORT=27020 ADMIN_PASSWORD=TEST_ONLY RCON_PASSWORD=TEST_ONLY
    TICK=100 VAC=false
    save_instance_config l4d2
}
`;

function run({ input = '', entry = 'main', failure = '', uid = '0', fixture = '', inspect } = {}) {
  const root = fs.mkdtempSync(path.join(tempRoot, 'l4d2-manage-test-'));
  const base = path.join(root, 'base');
  const config = path.join(base, '.config', 'instances', 'l4d2.conf');
  const compose = path.join(base, 'docker-compose.yaml');
  try {
    assert.equal((source.match(/^readonly BASE_DIR=.*$/gm) || []).length, 1);
    assert.match(source, /\nmain "\$@"\s*$/);
    let script = source.replace(/^readonly BASE_DIR=.*$/m,
      'readonly BASE_DIR=' + quote(shellPath(base)));
    script = script.replace(/\nmain "\$@"\s*$/, '\n' + mocks + '\n' + entry + '\n');
    // The real script's /data path and its automatic entry are never executed.
    assert.ok(!script.includes('readonly BASE_DIR="/data/l4d2"'));
    const scriptPath = path.join(root, 'harness.sh');
    fs.writeFileSync(scriptPath, script);
    if (typeof fixture === 'function') {
      fixture(base);
    } else if (fixture === 'config_directory') {
      fs.mkdirSync(config, { recursive: true });
    } else if (fixture === 'compose_directory') {
      fs.mkdirSync(compose, { recursive: true });
    } else if (fixture === 'legacy_config') {
      fs.mkdirSync(path.dirname(config), { recursive: true });
      fs.writeFileSync(config, `GAME_PORT=27016
MANAGER_PORT=27021
ADMIN_PASSWORD=TEST_ADMIN
RCON_PASSWORD=TEST_RCON
TICK=60
VAC=true
STEAM_API_KEY=${legacyKey}
`);
    } else if (fixture === 'legacy_compose') {
      fs.mkdirSync(base);
      fs.writeFileSync(compose, `volumes:
  l4d2-data:
    driver: local
    driver_opts:
      type: none
      o: bind
      device: ${shellPath(base)}/old game
  l4d2-plugins:
    driver: local
    driver_opts:
      type: none
      o: bind
      device: ${shellPath(base)}/old plugins
  l4d2-manager-data:
services:
  l4d2:
    image: laoyutang/l4d2-pure:latest
    environment:
      - L4D2_PORT=27016
      - L4D2_RCON_PASSWORD=TEST_RCON
      - L4D2_TICK=60
      - L4D2_VAC=true
  l4d2-manager:
    image: laoyutang/l4d2-manager-next:latest
    ports:
      - "27021:27020"
    environment:
      - L4D2_MANAGER_PASSWORD=TEST_ADMIN
      - STEAM_API_KEY=${legacyKey}
`);
    }
    const env = { ...process.env, BASH_ENV: '/dev/null', ENV: '/dev/null',
      LC_ALL: 'C.UTF-8', TEST_FAILURE: failure, TEST_UID: uid };
    delete env.SHELLOPTS;
    delete env.DOCKER_HOST;
    delete env.DOCKER_CONTEXT;
    if (typeof input === 'function') input = input(shellPath(base));
    const result = spawnSync(bash, ['--noprofile', '--norc', shellPath(scriptPath)], {
      cwd: root, env, input: Buffer.from(input), encoding: 'utf8', timeout: 10000,
      maxBuffer: 1024 * 1024, windowsHide: true
    });
    assert.ifError(result.error);
    assert.doesNotMatch(result.stderr, /UNEXPECTED_/);
    const readFile = name => fs.statSync(name, { throwIfNoEntry: false })?.isFile()
      ? fs.readFileSync(name, 'utf8') : '';
    inspect?.(base);
    return { ...result, base: shellPath(base), baseExists: fs.existsSync(base),
      configExists: fs.existsSync(config), config: readFile(config), compose: readFile(compose),
      deployCalls: (result.stdout.match(/MOCK_DOCKER_DEPLOY/g) || []).length,
      clearCalls: (result.stdout.match(/TRACE_CLEAR/g) || []).length };
  } finally {
    // Delete only this newly created, verified test directory.
    assert.equal(path.dirname(fs.realpathSync(root)), fs.realpathSync(tempRoot));
    assert.ok(path.basename(root).startsWith('l4d2-manage-test-'));
    fs.rmSync(root, { recursive: true, force: true });
  }
}

test('script version is 1.3.0', () => {
  assert.match(source, /^readonly SCRIPT_VERSION="1\.3\.0"$/m);
});

for (const [label, input, defaultValue, accepted] of [
  ['lowercase y', 'y\n', 'y', true], ['uppercase Y', 'Y\n', 'y', true],
  ['empty default yes', '\n', 'y', true], ['empty default no', '\n', 'n', false],
  ['CRLF y', 'y\r\n', 'y', true], ['literal yes', 'yes\n', 'y', false],
  ['explicit no', 'n\n', 'y', false]
]) {
  test('confirmation: ' + label, () => {
    const result = run({ input,
      entry: `if confirm test ${defaultValue}; then echo ACCEPT; else echo REJECT; fi` });
    assert.equal(result.status, 0);
    assert.match(result.stdout, accepted ? /ACCEPT/ : /REJECT/);
  });
}

for (const input of ['', 'y']) {
  test('confirmation rejects EOF, including an unterminated y: ' + JSON.stringify(input), () => {
    const result = run({ input, entry: 'if confirm test y; then echo ACCEPT; fi\necho AFTER' });
    assert.equal(result.status, 1);
    assert.doesNotMatch(result.stdout, /ACCEPT|AFTER/);
    assert.match(result.stderr, /输入读取失败/);
  });
}

test('non-root fails before directory creation or menu clearing', () => {
  const result = run({ uid: '1000' });
  assert.equal(result.status, 1);
  assert.equal(result.baseExists, false);
  assert.equal(result.clearCalls, 0);
  assert.match(result.stderr, /root.*sudo -i/);
});

for (const answer of ['y', 'Y', '']) {
  test('quick setup succeeds with ' + JSON.stringify(answer), () => {
    const result = run({ input: prefix + answer + '\n\n0\n' });
    assert.equal(result.status, 0, result.stderr);
    assert.equal(result.deployCalls, 1);
    assert.equal(result.configExists, true);
    assertVolumes(result.compose, 'l4d2', []);
    assert.doesNotMatch(result.config + result.compose, /STEAM_API_KEY/);
    assert.match(result.stdout, /安装完成/);
  });
}

test('explicit cancellation does not save or deploy', () => {
  const result = run({ input: prefix + 'n\n\n0\n' });
  assert.equal(result.status, 0);
  assert.equal(result.deployCalls, 0);
  assert.equal(result.configExists, false);
});

test('directory initialization failure stops before prompts', () => {
  const result = run({ failure: 'init', input: prefix + 'y\n' });
  assert.equal(result.status, 1);
  assert.equal(result.deployCalls, 0);
  assert.equal(result.clearCalls, 0);
  assert.match(result.stderr, /MOCK_MKDIR_PERMISSION_DENIED[\s\S]*无法创建配置目录/);
});

for (const [fixture, error, falseSuccess] of [
  ['config_directory', /保存实例配置失败/, /配置已保存|已生成|安装完成/],
  ['compose_directory', /生成 Compose 配置失败/, /已生成|安装完成/]
]) {
  test(fixture + ' failure stops before Docker and does not claim success', () => {
    const result = run({ fixture, input: prefix + 'y\n\n0\n' });
    assert.equal(result.status, 1);
    assert.equal(result.deployCalls, 0);
    assert.equal(result.clearCalls, 2);
    assert.match(result.stderr, error);
    assert.doesNotMatch(result.stdout, falseSuccess);
  });
}

test('failed cd retains its error and never deploys or clears the menu again', () => {
  const result = run({ failure: 'cd', input: prefix + 'y\n\n0\n' });
  assert.equal(result.status, 1);
  assert.equal(result.deployCalls, 0);
  assert.equal(result.clearCalls, 2);
  assert.match(result.stderr, /MOCK_CD_PERMISSION_DENIED[\s\S]*无法进入部署目录/);
});

for (const remainingInput of ['\n0\n', '']) {
  test('Docker failure retains original stderr with queued Enter or EOF: ' + JSON.stringify(remainingInput), () => {
    const result = run({ failure: 'docker', input: prefix + 'y\n' + remainingInput });
    assert.equal(result.status, 1);
    assert.equal(result.deployCalls, 1);
    assert.equal(result.clearCalls, 2);
    assert.match(result.stderr, /MOCK_COMPOSE_ORIGINAL_ERROR_EXIT_42[\s\S]*启动失败/);
    assert.doesNotMatch(result.stdout, /安装完成/);
  });
}

for (const [label, input] of [
  ['menu', ''], ['mirror confirmation', '9\n'], ['password', '9\nn\n'],
  ['game port', '9\nn\nTEST_ONLY\nTEST_ONLY\n'], ['final confirmation', prefix]
]) {
  test('EOF during ' + label + ' stops without deploying', () => {
    const result = run({ input });
    assert.equal(result.status, 1);
    assert.equal(result.deployCalls, 0);
    assert.match(result.stderr, /输入读取失败/);
  });
}

test('add instance also stops on Docker failure', () => {
  const result = run({ entry: 'ensure_dirs\nadd_instance', failure: 'docker',
    input: 'TEST_ONLY\nTEST_ONLY\n\n\n\nn\nn\ny\n' });
  assert.equal(result.status, 1);
  assert.equal(result.deployCalls, 1);
  assert.match(result.stderr, /MOCK_COMPOSE_ORIGINAL_ERROR_EXIT_42[\s\S]*启动失败/);
  assert.doesNotMatch(result.stdout, /已创建并启动/);
});

// Start in the instance menu. Accept the suggested ports and tick rate, decline VAC.
const addInstance = (root, confirm = 'y') => '1\nTEST_ONLY\nTEST_ONLY\n\n\n\nn\n' +
  (root === undefined ? 'n\n' : 'y\n' + root + '\n') + confirm + '\n\n';
const defaultRoot = '';
const dirs = ['game', 'plugins', 'manager'];

function legacyBindConfig(base, name, [game, plugins, manager]) {
  const folder = path.join(base, '.config', 'instances');
  fs.mkdirSync(folder, { recursive: true });
  fs.writeFileSync(path.join(folder, name + '.conf'),
    'GAME_PORT=27025\nMANAGER_PORT=27030\nADMIN_PASSWORD=TEST_ADMIN\nRCON_PASSWORD=TEST_RCON\n' +
    'TICK=60\nVAC=true\nBIND_MOUNT=true\nBIND_DATA_DIR=' + quote(shellPath(base) + '/' + game) +
    '\nBIND_PLUGINS_DIR=' + quote(shellPath(base) + '/' + plugins) +
    '\nBIND_MANAGER_DIR=' + quote(shellPath(base) + '/' + manager) + '\n');
}

function assertVolumes(compose, name, devices) {
  for (const [i, suffix] of ['data', 'plugins', 'manager-data'].entries()) {
    const volume = name + '-' + suffix;
    const body = compose.match(new RegExp('^  ' + volume + ':\\n((?:    .+\\n)*)', 'm'))?.[1];
    assert.equal(body, devices[i] ? '    driver: local\n    driver_opts:\n      type: none\n' +
      "      o: bind\n      device: '" + devices[i] + "'\n" : '', volume);
  }
}

test('instance menu creates three separate bind directories per instance', () => {
  const names = ['l4d2', 'l4d2-1'];
  const result = run({
    input: '3\n' + addInstance(defaultRoot).repeat(2) + '0\n0\n',
    inspect(base) {
      for (const name of names) {
        for (const dir of dirs) assert.ok(fs.statSync(path.join(base, 'instances', name, dir)).isDirectory());
      }
    }
  });
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.deployCalls, 2);
  assert.match(result.config, /^BIND_MANAGER_DIR=.+\/instances\/l4d2\/manager$/m);
  for (const name of names) {
    assertVolumes(result.compose, name, dirs.map(dir => result.base + '/instances/' + name + '/' + dir));
    assert.ok(result.compose.includes('      - ' + name + '-manager-data:/data\n'));
  }
});

test('one custom root creates three children and survives config reload and Compose-only import', () => {
  const folder = "game's # $HOME";
  const result = run({
    input: base => '3\n' + addInstance(base + '/' + folder + '///') + '0\n0\n',
    inspect(base) {
      for (const dir of dirs) assert.ok(fs.statSync(path.join(base, folder, dir)).isDirectory());
      assert.ok(!fs.existsSync(path.join(base, 'instances')));
    }
  });
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.deployCalls, 1);
  assert.equal(result.config.match(/^BIND_\w+_ID=''$/gm)?.length, 3);
  const devices = dirs.map(dir => result.base + "/game''s # $$HOME/" + dir);
  assertVolumes(result.compose, 'l4d2', devices);
  const imported = run({
    input: '0\n',
    fixture(base) {
      fs.mkdirSync(base);
      fs.writeFileSync(path.join(base, 'docker-compose.yaml'), result.compose);
    }
  });
  assert.equal(imported.status, 0, imported.stderr);
  assert.equal(imported.deployCalls, 0);
  assertVolumes(imported.compose, 'l4d2', devices);
});

test('editing an existing three-directory bind preserves independently configured paths', () => {
  const locations = ['old/game files', 'shared # plugins', 'another disk/panel'];
  const result = run({
    fixture(base) { legacyBindConfig(base, 'l4d2', locations); },
    input: '3\n2\n1\ns\ny\n\n\n0\n0\n',
    inspect(base) { assert.ok(!fs.existsSync(path.join(base, 'instances'))); }
  });
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.deployCalls, 1);
  assertVolumes(result.compose, 'l4d2', locations.map(dir => result.base + '/' + dir));
});

for (const edit of [false, true]) {
  test('mixed instances keep legacy volume types ' + (edit ? 'after editing' : 'on first generation'), () => {
    const result = run({
      fixture(base) {
        const folder = path.join(base, '.config', 'instances');
        fs.mkdirSync(folder, { recursive: true });
        const settings = 'ADMIN_PASSWORD=TEST_ADMIN\nRCON_PASSWORD=TEST_RCON\nTICK=60\nVAC=true\n';
        fs.writeFileSync(path.join(folder, 'l4d2-1.conf'), settings + 'GAME_PORT=27025\nMANAGER_PORT=27030\n' +
          'BIND_MOUNT=true\nBIND_DATA_DIR="$BASE_DIR/old game"\nBIND_PLUGINS_DIR="$BASE_DIR/old plugins"\n');
        fs.writeFileSync(path.join(folder, 'l4d2-2.conf'), settings + 'GAME_PORT=27035\nMANAGER_PORT=27040\n');
      },
      entry: 'BIND_MANAGER_DIR="$BASE_DIR/stale"\nmain',
      input: '3\n' + addInstance(defaultRoot) + (edit ? '2\n2\ns\ny\n\n\n' : '') + '0\n0\n',
      inspect(base) {
        const saved = fs.readFileSync(path.join(base, '.config', 'instances', 'l4d2-1.conf'), 'utf8');
        if (edit) assert.match(saved, /^BIND_MANAGER_DIR=''$/m);
        else assert.doesNotMatch(saved, /BIND_MANAGER_DIR/);
        assert.ok(!fs.existsSync(path.join(base, 'instances', 'l4d2-1')));
      }
    });
    assert.equal(result.status, 0, result.stderr);
    assert.equal(result.deployCalls, edit ? 2 : 1);
    assertVolumes(result.compose, 'l4d2', dirs.map(dir => result.base + '/instances/l4d2/' + dir));
    assertVolumes(result.compose, 'l4d2-1', [result.base + '/old game', result.base + '/old plugins']);
    assertVolumes(result.compose, 'l4d2-2', []);
  });
}

test('declining bind keeps three ordinary volumes', () => {
  const result = run({ input: '3\n' + addInstance() + '0\n0\n' });
  assert.equal(result.status, 0, result.stderr);
  assertVolumes(result.compose, 'l4d2', []);
});

test('cancelling creation leaves no bind directories or config', () => {
  const result = run({
    input: '3\n' + addInstance(defaultRoot, 'n') + '0\n0\n',
    inspect(base) { assert.ok(!fs.existsSync(path.join(base, 'instances'))); }
  });
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.configExists, false);
  assert.equal(result.deployCalls, 0);
});

for (const root of ['./server', '///']) {
  test('invalid instance root stops before creating directories or deploying: ' + root, () => {
    const result = run({ input: '3\n' + addInstance(root) });
    assert.equal(result.status, 1);
    assert.match(result.stderr, /实例数据根目录.*绝对路径/);
    assert.equal(result.configExists, false);
    assert.equal(result.deployCalls, 0);
  });
}

test('a newline in a saved bind path cannot truncate existing Compose', () => {
  const result = run({
    entry: 'generate_compose',
    fixture(base) {
      const folder = path.join(base, '.config', 'instances');
      fs.mkdirSync(folder, { recursive: true });
      fs.writeFileSync(path.join(folder, 'l4d2.conf'), "BIND_MOUNT=true\nBIND_MANAGER_DIR=$'/bad\\npath'\n");
      fs.writeFileSync(path.join(base, 'docker-compose.yaml'), 'keep');
    }
  });
  assert.equal(result.status, 1);
  assert.match(result.stderr, /绑定目录含有控制字符/);
  assert.equal(result.compose, 'keep');
});

test('missing device on a second instance prevents a partial Compose import', () => {
  const original = 'volumes:\n  l4d2-1-manager-data:\n    driver_opts:\n      o: bind\nservices:\n  l4d2:\n  l4d2-1:\n';
  const result = run({
    input: '0\n',
    fixture(base) {
      fs.mkdirSync(base);
      fs.writeFileSync(path.join(base, 'docker-compose.yaml'), original);
    }
  });
  assert.equal(result.status, 1);
  assert.match(result.stderr, /无法读取绑定目录.*l4d2-1-manager-data/);
  assert.equal(result.configExists, false);
  assert.equal(result.compose, original);
});

test('adding then deleting an instance keeps bind contents and removes the same three Docker volumes', () => {
  const files = base => dirs.map(dir => path.join(base, 'instances', 'l4d2', dir, 'existing.txt'));
  const result = run({
    fixture(base) {
      for (const file of files(base)) {
        fs.mkdirSync(path.dirname(file), { recursive: true });
        fs.writeFileSync(file, 'keep');
      }
    },
    input: '3\n' + addInstance(defaultRoot) + '3\n1\ny\n\n\n0\n0\n',
    inspect(base) {
      for (const file of files(base)) assert.equal(fs.readFileSync(file, 'utf8'), 'keep');
    }
  });
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.configExists, false);
  assert.equal(result.compose, '');
  assert.deepEqual(result.stdout.match(/^MOCK_REMOVE .+$/gm), [
    'MOCK_REMOVE stop l4d2 l4d2-manager', 'MOCK_REMOVE rm -f l4d2 l4d2-manager',
    'MOCK_REMOVE volume rm l4d2_l4d2-data', 'MOCK_REMOVE volume rm l4d2_l4d2-plugins',
    'MOCK_REMOVE volume rm l4d2_l4d2-manager-data'
  ]);
});

const addAndSelectRemoval = '3\n' + addInstance(defaultRoot) + '3\n1\n';
const confirmRemoval = (cleanup = 'y') => 'y\n' + cleanup + '\n\n0\n0\n';
const inspectKept = kept => base => {
  const root = path.join(base, 'instances', 'l4d2');
  assert.ok(fs.statSync(path.dirname(root)).isDirectory());
  assert.equal(fs.existsSync(root), kept.length > 0, 'default instance root');
  for (const dir of dirs) {
    const leaf = path.join(root, dir);
    if (kept.includes(dir)) assert.equal(fs.readFileSync(path.join(leaf, 'mock.txt'), 'utf8'), 'data');
    else assert.equal(fs.existsSync(leaf), false, dir);
  }
};

for (const answer of ['', 'n', 'yes', 'y']) {
  test('bind cleanup requires an explicit y, reply ' + JSON.stringify(answer), () => {
    const result = run({
      input: addAndSelectRemoval + confirmRemoval(answer),
      inspect: inspectKept(answer === 'y' ? [] : dirs)
    });
    assert.equal(result.status, 0, result.stderr);
    assert.equal(result.configExists, false);
    const [, listed] = result.stdout.split('以下为绑定的宿主机目录');
    assert.ok(listed);
    for (const dir of dirs) assert.ok(listed.includes(result.base + '/instances/l4d2/' + dir));
  });
}

for (const [label, input, status] of [['cancel', 'n\n\n0\n0\n', 0], ['EOF at cleanup prompt', 'y\n', 1]]) {
  test('no removal on ' + label, () => {
    const result = run({ input: addAndSelectRemoval + input, inspect: inspectKept(dirs) });
    assert.equal(result.status, status, result.stderr);
    assert.equal(result.configExists, true);
    assert.doesNotMatch(result.stdout, /MOCK_REMOVE/);
  });
}

test('ordinary volumes need only the instance confirmation', () => {
  const result = run({ input: '3\n' + addInstance() + '3\n1\ny\n\n0\n0\n' });
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.configExists, false);
  assert.doesNotMatch(result.stdout, /以下为绑定的宿主机目录/);
});

test('legacy two-directory binds are listed and retained without ownership records', () => {
  const result = run({
    fixture(base) {
      const folder = path.join(base, '.config', 'instances');
      fs.mkdirSync(folder, { recursive: true });
      fs.writeFileSync(path.join(folder, 'l4d2.conf'), 'BIND_MOUNT=true\n' +
        'BIND_DATA_DIR="$BASE_DIR/instances/l4d2/game"\nBIND_PLUGINS_DIR="$BASE_DIR/instances/l4d2/plugins"\n');
      for (const dir of ['game', 'plugins']) {
        const leaf = path.join(base, 'instances', 'l4d2', dir);
        fs.mkdirSync(leaf, { recursive: true });
        fs.writeFileSync(path.join(leaf, 'mock.txt'), 'data');
      }
    },
    input: '3\n3\n1\n' + confirmRemoval(),
    inspect: inspectKept(['game', 'plugins'])
  });
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.configExists, false);
  assert.ok(result.stdout.includes('游戏目录: ' + result.base + '/instances/l4d2/game'));
  assert.ok(result.stdout.includes('插件目录: ' + result.base + '/instances/l4d2/plugins'));
  assert.doesNotMatch(result.stdout, /面板目录:/);
});

test('removing all three children leaves unrelated and hidden files in the instance root', () => {
  const files = ['.keep', 'notes.txt'];
  const result = run({
    fixture(base) {
      const root = path.join(base, 'instances', 'l4d2');
      fs.mkdirSync(root, { recursive: true });
      for (const file of files) fs.writeFileSync(path.join(root, file), 'keep');
    },
    input: addAndSelectRemoval + confirmRemoval(),
    inspect(base) {
      const root = path.join(base, 'instances', 'l4d2');
      assert.deepEqual(fs.readdirSync(root).sort(), files);
      for (const file of files) assert.equal(fs.readFileSync(path.join(root, file), 'utf8'), 'keep');
    }
  });
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.configExists, false);
});

test('cleanup preserves the default root, unrelated files and pre-existing children', () => {
  const result = run({
    fixture(base) {
      const root = path.join(base, 'instances', 'l4d2');
      fs.mkdirSync(path.join(root, 'game'), { recursive: true });
      fs.writeFileSync(path.join(root, 'notes.txt'), 'keep');
    },
    input: addAndSelectRemoval + confirmRemoval(),
    inspect(base) {
      inspectKept(['game'])(base);
      assert.equal(fs.readFileSync(path.join(base, 'instances', 'l4d2', 'notes.txt'), 'utf8'), 'keep');
    }
  });
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.configExists, false);
});

test('cleanup preserves a custom root, its three children and unrelated files', () => {
  const result = run({
    fixture(base) {
      const root = path.join(base, 'custom folder');
      fs.mkdirSync(root, { recursive: true });
      fs.writeFileSync(path.join(root, 'notes.txt'), 'keep');
    },
    input: base => '3\n' + addInstance(base + '/custom folder/') + '3\n1\n' + confirmRemoval(),
    inspect(base) {
      const root = path.join(base, 'custom folder');
      for (const dir of dirs) assert.ok(fs.statSync(path.join(root, dir)).isDirectory());
      assert.equal(fs.readFileSync(path.join(root, 'notes.txt'), 'utf8'), 'keep');
    }
  });
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.configExists, false);
});

test('cleanup skips shared and overlapping binds of other instances', () => {
  const result = run({
    fixture(base) {
      legacyBindConfig(base, 'l4d2-1', ['instances/l4d2/game', 'instances/l4d2/plugins/sub', 'old panel']);
    },
    input: addAndSelectRemoval + confirmRemoval(),
    inspect: inspectKept(['game', 'plugins'])
  });
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.configExists, false);
  assert.match(result.compose, /l4d2-1-manager-data:/);
});

test('an empty instance root is kept if another instance references a path under it', () => {
  const result = run({
    fixture(base) {
      legacyBindConfig(base, 'l4d2-1', ['instances/l4d2/reserved', 'old plugins', 'old panel']);
    },
    input: addAndSelectRemoval + confirmRemoval(),
    inspect(base) {
      assert.deepEqual(fs.readdirSync(path.join(base, 'instances', 'l4d2')), []);
    }
  });
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stdout, /保留实例根目录.*独占性/);
});

test('removing the first of two instances tolerates unrelated Docker netns mounts', () => {
  const result = run({
    failure: 'docker_netns',
    input: '3\n' + addInstance(defaultRoot).repeat(2) + '3\n1\n' + confirmRemoval(),
    inspect(base) {
      inspectKept([])(base);
      for (const dir of dirs) {
        assert.ok(fs.statSync(path.join(base, 'instances', 'l4d2-1', dir)).isDirectory());
      }
    }
  });
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.configExists, false);
  assert.equal(result.stdout.match(/已删除本地目录/g)?.length, 3, result.stdout.slice(-700));
  assertVolumes(result.compose, 'l4d2-1', dirs.map(dir => result.base + '/instances/l4d2-1/' + dir));
});

for (const [failure, kept, reason] of [
  ['in_use', ['game', 'plugins']], ['mounted', ['game'], /目录内存在挂载点/], ['replaced', ['plugins']], ['unknown', dirs],
  ['alias', ['game']], ['mounted_source', ['manager'], /与其他挂载的源路径重叠/], ['mismatch', ['manager']],
  ['nested_netns', ['game'], /目录内存在挂载点/], ['invalid_root', dirs, /无法识别挂载记录/],
  ['malformed_netns', dirs, /无法识别挂载记录/], ['unreadable_mounts', dirs, /无法读取挂载表/],
  ['cleanup_failed', ['plugins'], /清理失败/]
]) {
  test('cleanup skips protected paths: ' + failure, () => {
    const result = run({ failure, input: addAndSelectRemoval + confirmRemoval(), inspect: inspectKept(kept) });
    assert.equal(result.status, 0, result.stderr);
    assert.equal(result.configExists, false);
    if (reason) assert.match(result.stdout, reason);
  });
}

for (const failure of ['container', 'volume']) {
  test('failed ' + failure + ' removal keeps the config and all bind files', () => {
    const result = run({ failure, input: addAndSelectRemoval + confirmRemoval(), inspect: inspectKept(dirs) });
    assert.equal(result.configExists, true);
    assert.match(result.stdout, /MOCK_REMOVE/);
    assert.doesNotMatch(result.stdout, /实例 \[l4d2\] 已删除/);
  });
}

test('partial removal can be retried without cleaning local directories', () => {
  const result = run({ failure: 'retry', input: addAndSelectRemoval + confirmRemoval(), inspect: inspectKept(dirs) });
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.configExists, false);
  assert.deepEqual(result.stdout.match(/^MOCK_REMOVE .+$/gm), [
    'MOCK_REMOVE volume rm l4d2_l4d2-plugins', 'MOCK_REMOVE volume rm l4d2_l4d2-manager-data'
  ]);
});

test('failed Docker inventory cannot be treated as missing resources', () => {
  const result = run({ failure: 'inventory', input: addAndSelectRemoval + confirmRemoval(), inspect: inspectKept(dirs) });
  assert.equal(result.configExists, true);
  assert.doesNotMatch(result.stdout, /MOCK_REMOVE|实例 \[l4d2\] 已删除/);
});

test('bind directory failure stops before saving or deploying', () => {
  const result = run({ failure: 'bind', input: '3\n' + addInstance(defaultRoot) });
  assert.equal(result.status, 1);
  assert.equal(result.deployCalls, 0);
  assert.equal(result.configExists, false);
  assert.match(result.stderr, /MOCK_MKDIR_PERMISSION_DENIED[\s\S]*bind 挂载目录失败/);
});

test('edit-and-restart retains deployment errors', () => {
  const result = run({ entry: 'seed_instance\nselect_instance() { echo l4d2; }\nedit_instance',
    failure: 'docker', input: 's\ny\n\n0\n' });
  assert.equal(result.status, 1);
  assert.equal(result.deployCalls, 1);
  assert.match(result.stderr, /MOCK_COMPOSE_ORIGINAL_ERROR_EXIT_42[\s\S]*重启失败/);
  assert.doesNotMatch(result.stdout, /已更新并重启/);
});

for (const [fixture, entry, input, deployCalls] of [
  ['legacy_config', 'select_instance() { echo l4d2; }\nedit_instance', '2\n0\ns\ny\n\n', 1],
  ['legacy_compose', 'try_import_existing', '', 0]
]) {
  test(fixture + ' retains instance settings without keeping the old Steam API key', () => {
    const result = run({ fixture, entry, input });
    assert.equal(result.status, 0, result.stderr);
    assert.equal(result.deployCalls, deployCalls);
    assert.match(result.config, /^GAME_PORT=27016\nMANAGER_PORT=27021\nADMIN_PASSWORD=TEST_ADMIN\nRCON_PASSWORD=TEST_RCON\nTICK=60\nVAC=true$/m);
    assert.match(result.compose, /"27021:27020"/);
    assert.match(result.compose, /L4D2_MANAGER_PASSWORD=TEST_ADMIN/);
    if (fixture === 'legacy_compose') {
      assertVolumes(result.compose, 'l4d2', [result.base + '/old game', result.base + '/old plugins']);
    }
    assert.doesNotMatch(result.config + result.compose, /STEAM_API_KEY/);
    assert.ok(!(result.stdout + result.stderr).includes(legacyKey));
  });
}

test('rebuild retains deployment errors without returning to the menu', () => {
  const result = run({ entry: 'seed_instance\nmenu_images', failure: 'docker', input: '6\n\n0\n' });
  assert.equal(result.status, 1);
  assert.equal(result.deployCalls, 1);
  assert.equal(result.clearCalls, 1);
  assert.match(result.stderr, /MOCK_COMPOSE_ORIGINAL_ERROR_EXIT_42[\s\S]*重建失败/);
  assert.doesNotMatch(result.stdout, /所有实例已重建/);
});

const hubImage = 'laoyutang/l4d2-manager-next:latest';
const customImage = 'registry.example:5000/laoyutang/l4d2-manager-next:v2';
const managerUp = 'up -d --no-deps --no-build --pull never ';
const managerNames = ['l4d2', 'l4d2-1', 'l4d2-7'];

// Start from main, with a Compose file whose registries differ from the script's mirror setting.
function updateMenu({ input = '8\ny\n', failure = '', names = ['l4d2'], configured = names } = {}) {
  const yaml = 'services:\n  metrics-manager:\n    image: unrelated\n' + names.map(name =>
    '  ' + name + ':\n    image: game\n  ' + name + '-manager:\n    image: ' +
    (name === 'l4d2-7' ? customImage : hubImage) + '\n').join('');
  const result = run({ input, failure, fixture(base) {
    const configs = path.join(base, '.config', 'instances');
    fs.mkdirSync(configs, { recursive: true });
    for (const name of configured) fs.writeFileSync(path.join(configs, name + '.conf'), 'MANAGER_PORT=27020\n');
    fs.writeFileSync(path.join(base, 'docker-compose.yaml'), yaml);
  }});
  assert.equal(result.compose, yaml);
  assert.equal(result.config, 'MANAGER_PORT=27020\n');
  assert.match(result.stdout, /MENU 8 一键更新所有面板/);
  assert.doesNotMatch(result.stdout, /MENU 9 |MOCK_REMOVE|MOCK_DOCKER_DEPLOY/);
  const calls = result.stdout.split('\n').filter(line => line.startsWith('DOCKER '))
    .map(line => line.slice(7).replace('compose -f ' + result.base + '/docker-compose.yaml ', ''));
  return { ...result, calls };
}

test('main hides and rejects 8 without instances, keeps 9 for installation only', () => {
  const empty = run({ input: '8\n\n0\n' });
  assert.equal(empty.status, 0, empty.stderr);
  assert.match(empty.stdout, /MENU 9 一键安装启动[\s\S]*无效选择/);
  assert.doesNotMatch(empty.stdout, /MENU 8 |DOCKER |一键更新所有面板/);
  const installed = updateMenu({ input: '9\n\n0\n' });
  assert.equal(installed.status, 0, installed.stderr);
  assert.match(installed.stdout, /无效选择/);
  assert.deepEqual(installed.calls, []);
});

for (const answer of ['n', '', 'yes']) {
  test('8 cancels before Docker on ' + JSON.stringify(answer), () => {
    const result = updateMenu({ input: '8\n' + answer + '\n\n0\n' });
    assert.equal(result.status, 0, result.stderr);
    assert.match(result.stdout, /已取消更新/);
    assert.deepEqual(result.calls, []);
  });
}

test('8 never treats EOF as a confirmation', () => {
  const result = updateMenu({ input: '8\ny' });
  assert.equal(result.status, 1);
  assert.match(result.stderr, /输入读取失败/);
  assert.deepEqual(result.calls, []);
});

test('8 runs unattended after one y, even when the image is unchanged', () => {
  const result = updateMenu();
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.stderr, '');
  assert.match(result.stdout, /已停止的面板也会启动[\s\S]*下载、上传、导入[\s\S]*DOCKER /);
  assert.deepEqual(result.calls, [
    'config --services', 'config --images l4d2-manager', 'pull ' + hubImage,
    'image inspect --format {{.Id}} ' + hubImage, managerUp + 'l4d2-manager',
    'ps -q l4d2-manager', 'inspect --format {{.State.Status}} {{.Image}} id-l4d2-manager',
    'exec id-l4d2-manager busybox wget -Y off -q -T 2 -O - --post-data= http://127.0.0.1:27020/getVersion',
    'image prune -f'
  ]);
  assert.match(result.stdout, /已就绪，版本 v1\.0\.0[\s\S]*所有面板已更新并就绪[\s\S]*dangling 镜像清理完成/);
});

test('8 starts stopped managers too, deduplicates pulls and verifies every manager before pruning', () => {
  const { status, stderr, calls } = updateMenu({ names: managerNames, input: '8\nY\n' });
  assert.equal(status, 0, stderr);
  assert.deepEqual(calls.filter(c => /^(pull |up |ps |image prune)/.test(c)), [
    'pull ' + hubImage, 'pull ' + customImage, managerUp + 'l4d2-manager l4d2-1-manager l4d2-7-manager',
    'ps -q l4d2-manager', 'ps -q l4d2-1-manager', 'ps -q l4d2-7-manager', 'image prune -f'
  ]);
  assert.deepEqual(calls.filter(c => c.startsWith('exec ')).map(c => c.split(' ')[1]),
    managerNames.map(name => 'id-' + name + '-manager'));
  assert.equal(calls.at(-1), 'image prune -f');
});

test('8 refuses a partial set of manager services or instance configs before pulling', () => {
  for (const options of [{ names: managerNames, configured: ['l4d2'] }, { configured: managerNames }]) {
    const result = updateMenu(options);
    assert.equal(result.status, 1);
    assert.match(result.stderr, /实例配置/);
    assert.deepEqual(result.calls, ['config --services']);
  }
});

for (const [failure, message, deploy] of [
  ['config', /无法解析 Compose 服务/, false],
  ['ambiguous', /唯一的面板镜像/, false],
  ['pull', /MOCK_PULL_FAILED[\s\S]*未部署面板/, false],
  ['image_inspect', /无法读取.*镜像 ID/, false],
  ['up', /MOCK_UP_FAILED[\s\S]*面板部署失败/, true],
  ['missing', /唯一运行中的容器/, true],
  ['mismatch', /镜像不匹配/, true],
  ['exited', /未运行/, true],
  ['timeout', /就绪检查/, true],
  ['invalid_version', /l4d2-7-manager.*就绪检查/, true]
]) {
  test('8 stops without cleanup on ' + failure, () => {
    const result = updateMenu({ names: managerNames, failure });
    assert.equal(result.status, 1, result.stderr);
    assert.match(result.stderr, message);
    assert.equal(result.clearCalls, 1);
    assert.doesNotMatch(result.stdout, /所有面板已更新|DOCKER image prune/);
    assert.equal(result.calls.some(c => c.startsWith('up ')), deploy);
    if (!deploy || failure === 'up') assert.doesNotMatch(result.stdout, /DOCKER .* ps -q|DOCKER exec/);
    if (failure === 'timeout') {
      assert.equal(result.calls.filter(c => c.startsWith('exec ')).length, 10);
      assert.equal((result.stdout + result.stderr).match(/Connection refused/g)?.length, 1);
      assert.match(result.stderr, /Connection refused \(attempt 10\)[\s\S]*\[l4d2-manager\].*就绪检查.*已跳过镜像清理/);
    }
  });
}

test('8 retries a starting panel and only prunes once', () => {
  const result = updateMenu({ failure: 'startup' });
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.stderr, '');
  assert.doesNotMatch(result.stdout, /Connection refused/);
  assert.match(result.stdout, /\[l4d2-manager\] 已就绪，版本 v1\.0\.0/);
  assert.equal(result.calls.filter(c => c.startsWith('exec ')).length, 2);
  assert.equal(result.calls.filter(c => c === 'image prune -f').length, 1);
});

test('8 stays quiet when the second of three panels becomes ready on its last attempt', () => {
  const result = updateMenu({ names: managerNames, failure: 'late_startup' });
  assert.equal(result.status, 0, result.stderr);
  assert.equal(result.stderr, '');
  assert.doesNotMatch(result.stdout, /Connection refused/);
  assert.equal(result.calls.filter(c => c.startsWith('exec id-l4d2-1-manager ')).length, 10);
  assert.equal(result.stdout.match(/已就绪，版本/g)?.length, 3);
  assert.equal(result.calls.at(-1), 'image prune -f');
});

test('8 reports a prune failure separately after a successful update', () => {
  const result = updateMenu({ failure: 'prune' });
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stdout, /所有面板已更新并就绪[\s\S]*dangling 镜像清理失败/);
  assert.doesNotMatch(result.stdout, /清理完成/);
  assert.equal(result.calls.at(-1), 'image prune -f');
});

test('2 → 2 → 6 still pulls from the configured mirror and runs project-wide up', () => {
  const result = run({ entry: 'seed_instance\nmain', input: '2\n2\n\n6\n\n0\n0\n' });
  assert.equal(result.status, 0, result.stderr);
  assert.match(result.stdout, /DOCKER pull docker\.cnb\.cool\/laoyutang\/l4d2-manager-next:latest/);
  assert.match(result.stdout, /DOCKER compose up -d\n[\s\S]*DOCKER image prune -f\n/);
});
