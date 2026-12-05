# Formule Homebrew de Sillage (binaires précompilés).
# Mise à jour automatiquement par le workflow de release à chaque tag.
class Sillage < Formula
  desc "Calm web dashboard to pilot AI coding agents across your projects"
  homepage "https://github.com/Halleck45/sillage"
  version "0.18.0"
  license "MIT"

  on_macos do
    on_arm do
      url "https://github.com/Halleck45/sillage/releases/download/v0.18.0/sillage_darwin_arm64"
      sha256 "d668389139e6f9bcc88a999d9129d20cc8835a5aee4479dc04c734976f7bd8c7"
    end
    on_intel do
      url "https://github.com/Halleck45/sillage/releases/download/v0.18.0/sillage_darwin_amd64"
      sha256 "d6701dcd575fb7a583f6fde165bbd88ec24524df198416b8372c1eef61e6201f"
    end
  end

  on_linux do
    on_arm do
      url "https://github.com/Halleck45/sillage/releases/download/v0.18.0/sillage_linux_arm64"
      sha256 "3494a6389cfa9172a85665dacab88aaa9b5f465e6754852d0bca0ab6d2385027"
    end
    on_intel do
      url "https://github.com/Halleck45/sillage/releases/download/v0.18.0/sillage_linux_amd64"
      sha256 "665df9be8a77e70af7eb1ea4b8c7d79e1e5033acadb13e63fe1732d407c7ea40"
    end
  end

  def install
    bin.install Dir["sillage_*"].first => "sillage"
  end

  # `brew services start sillage` : lancement à l'ouverture de session
  # (launchd sous macOS, systemd --user sous Linux).
  service do
    run [opt_bin/"sillage"]
    keep_alive true
    log_path var/"log/sillage.log"
    error_log_path var/"log/sillage.log"
    # Sillage lance des CLI (claude, codex, copilot, agy, kiro-cli, git, gh, glab). Sans PATH explicite,
    # un service ne voit qu'un PATH minimal et tous les agents seraient signalés
    # « binaire absent du PATH ». On ajoute ~/.local/bin, où atterrissent la
    # plupart des installeurs de CLI d'agents.
    environment_variables PATH: "#{std_service_path_env}:#{Dir.home}/.local/bin"
  end

  test do
    assert_match "listen address", shell_output("#{bin}/sillage --help 2>&1")
  end
end
