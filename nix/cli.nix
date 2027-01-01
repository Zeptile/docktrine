# The docktrine CLI, for the flake's packages.
#
# vendorHash follows go.mod and go.sum. After changing them, set it to
# lib.fakeHash, build, and copy the hash that Nix says it got.
{
  lib,
  stdenv,
  buildGoModule,
  installShellFiles,
  versionCheckHook,
  # The flake's commit and its day (YYYY-MM-DD), empty when it has none
  commit ? "",
  date ? "",
  # Has changes that aren't committed
  dirty ? false,
}:
let
  # A flake can't see its tag. The newest entry of the change log is the
  # release a tagged commit is, since releasing needs one (docs/releasing.md).
  # Prereleases have none, so they'd say the release before: docs/cli.md says
  # they aren't supported
  entry = lib.findFirst (m: m != null) (throw "CHANGELOG.md has no release") (
    map (builtins.match "## v([0-9]+\\.[0-9]+\\.[0-9]+).*") (
      lib.splitString "\n" (builtins.readFile ../CHANGELOG.md)
    )
  );
  version = lib.head entry + lib.optionalString dirty "-dirty";
  pkg = "github.com/Zeptile/docktrine/internal/version";
in
buildGoModule {
  pname = "docktrine";
  inherit version;

  # Only what the CLI is built from, so other changes don't rebuild it. The
  # tests would need more of the repository, and run in CI
  src = lib.fileset.toSource {
    root = ../.;
    fileset = lib.fileset.difference (lib.fileset.unions [
      ../go.mod
      ../go.sum
      ../cmd/cli
      ../internal
      ../lb/patches
    ]) (lib.fileset.fileFilter (f: f.hasExt "go" && lib.hasSuffix "_test.go" f.name) ../.);
  };
  vendorHash = "sha256-+Z+oJNn/DhwgAh3AzU0KEsgpbXvrVMgsldBcnzNxR78=";

  subPackages = [ "cmd/cli" ];
  env.CGO_ENABLED = 0;
  ldflags = [
    "-s"
    "-w"
    "-X ${pkg}.Version=v${version}"
    "-X ${pkg}.Commit=${commit}"
    "-X ${pkg}.Date=${date}"
  ];

  nativeBuildInputs = [ installShellFiles ];
  postInstall = ''
    mv $out/bin/cli $out/bin/docktrine
  ''
  + lib.optionalString (stdenv.buildPlatform.canExecute stdenv.hostPlatform) ''
    export HOME=$TMPDIR
    installShellCompletion --cmd docktrine \
      --bash <($out/bin/docktrine completion bash) \
      --zsh <($out/bin/docktrine completion zsh) \
      --fish <($out/bin/docktrine completion fish)
  '';

  doInstallCheck = true;
  nativeInstallCheckInputs = [ versionCheckHook ];

  meta = {
    description = "Deploy apps and compose stacks to your own Docker servers";
    homepage = "https://github.com/Zeptile/docktrine";
    mainProgram = "docktrine";
    platforms = lib.platforms.unix;
  };
}
