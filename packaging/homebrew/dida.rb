class Dida < Formula
  desc "JSON-first CLI for Dida365 and TickTick"
  homepage "https://github.com/DeliciousBuding/dida-cli"
  version "0.2.11"
  license "MIT"

  on_macos do
    if Hardware::CPU.arm?
      url "https://github.com/DeliciousBuding/dida-cli/releases/download/v0.2.11/dida_v0.2.11_darwin_arm64.tar.gz"
      sha256 "ff7e02ef47c44ee033d4b40ae97da4e6e1983207aafa3e9029027ebe69c41724"
    else
      url "https://github.com/DeliciousBuding/dida-cli/releases/download/v0.2.11/dida_v0.2.11_darwin_amd64.tar.gz"
      sha256 "96d2dc1233203f9ae3068aa62d4acf696165b8e73f92b1e3a75ea7ee92c4c484"
    end
  end

  on_linux do
    if Hardware::CPU.arm?
      url "https://github.com/DeliciousBuding/dida-cli/releases/download/v0.2.11/dida_v0.2.11_linux_arm64.tar.gz"
      sha256 "793fda4ddb33005217812873e3fd1d595066e925e3bcb4d689242e5f31f29900"
    else
      url "https://github.com/DeliciousBuding/dida-cli/releases/download/v0.2.11/dida_v0.2.11_linux_amd64.tar.gz"
      sha256 "149436ef51c0eaa1697e1b2dc67400babd3cdae952327f6b1fc8617338a0a220"
    end
  end

  def install
    binary = Dir["**/dida"].find { |path| File.file?(path) }
    odie "dida binary not found in release archive" unless binary

    bin.install binary => "dida"
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/dida version")
    assert_match "\"ok\": true", shell_output("#{bin}/dida doctor --json")
  end
end
