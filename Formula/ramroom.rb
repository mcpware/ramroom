class Ramroom < Formula
  desc "Queue memory-intensive jobs from Claude Code and Codex"
  homepage "https://github.com/mcpware/ramroom"
  version "0.3.0"
  license "MIT"

  on_macos do
    on_arm do
      url "https://github.com/mcpware/ramroom/releases/download/v#{version}/ramroom-darwin-arm64.tar.gz"
      sha256 "f5c6e67866447f55a107623640a33594e874d39d92304c158cf9001cf313f7f0"
    end
    on_intel do
      url "https://github.com/mcpware/ramroom/releases/download/v#{version}/ramroom-darwin-amd64.tar.gz"
      sha256 "65151f1868dc915da3e11f622e1ea1a5d954e95540ab65fd4767f4b67dfbdc14"
    end
  end

  on_linux do
    on_arm do
      url "https://github.com/mcpware/ramroom/releases/download/v#{version}/ramroom-linux-arm64.tar.gz"
      sha256 "a8ac4e7dd788ea23594032a628475ebcc6c81cda4c53dc73e95acf92b01f0a6e"
    end
    on_intel do
      url "https://github.com/mcpware/ramroom/releases/download/v#{version}/ramroom-linux-amd64.tar.gz"
      sha256 "d93a0af08dc9904f4d6c25c6a07f3f2fac5f65898fe42ec78f98a43f2ba3a76a"
    end
  end

  def install
    bin.install "ramroom"
  end

  test do
    assert_equal "ramroom #{version}", shell_output("#{bin}/ramroom version").strip
  end
end
