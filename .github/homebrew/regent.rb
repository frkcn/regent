# Written by regent's release workflow (.github/workflows/release.yml in frkcn/regent) from
# .github/homebrew/regent.rb there: edit that one, not the copy in the tap.
class Regent < Formula
  desc "Disposable Linux and macOS machines on your Mac, for you and your coding agents"
  homepage "https://regent.c4n.dev"
  url "https://github.com/frkcn/regent/releases/download/v@VERSION@/regent-@VERSION@-darwin-arm64.tar.gz"
  version "@VERSION@"
  sha256 "@SHA256@"
  license "Apache-2.0"

  depends_on arch: :arm64
  depends_on :macos

  def install
    bin.install "regent"
    generate_completions_from_executable(bin/"regent", "completion")
  end

  def caveats
    <<~EOS
      Set up Apple container for Linux machines (asks before each step):
        regent setup
      Teach your coding agents to use regent:
        regent skill setup
    EOS
  end

  test do
    assert_match "regent #{version}", shell_output("#{bin}/regent version")
  end
end
