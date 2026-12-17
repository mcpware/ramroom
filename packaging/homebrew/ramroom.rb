class Ramroom < Formula
  desc "Queue memory-intensive jobs from Claude Code and Codex"
  homepage "https://github.com/mcpware/ramroom"
  version "@VERSION@"
  license "MIT"

  on_macos do
    on_arm do
      url "https://github.com/mcpware/ramroom/releases/download/v#{version}/ramroom-darwin-arm64.tar.gz"
      sha256 "@SHA256_darwin_arm64@"
    end
    on_intel do
      url "https://github.com/mcpware/ramroom/releases/download/v#{version}/ramroom-darwin-amd64.tar.gz"
      sha256 "@SHA256_darwin_amd64@"
    end
  end

  on_linux do
    on_arm do
      url "https://github.com/mcpware/ramroom/releases/download/v#{version}/ramroom-linux-arm64.tar.gz"
      sha256 "@SHA256_linux_arm64@"
    end
    on_intel do
      url "https://github.com/mcpware/ramroom/releases/download/v#{version}/ramroom-linux-amd64.tar.gz"
      sha256 "@SHA256_linux_amd64@"
    end
  end

  def install
    bin.install "ramroom"
  end

  test do
    assert_equal "ramroom #{version}", shell_output("#{bin}/ramroom version").strip
  end
end
