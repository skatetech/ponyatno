#!/usr/bin/env bash
# One-time server setup for bims.su. Runs ON the server (via ssh myserver).
# Idempotent: safe to re-run. Installs Docker + compose plugin, adds swap
# (the box has ~1.9G RAM), and prepares the app directory.
set -euo pipefail

echo "== server setup =="

if ! command -v docker >/dev/null 2>&1; then
  echo "installing docker..."
  sudo apt-get update -y
  sudo apt-get install -y docker.io docker-compose-v2
  sudo systemctl enable --now docker
else
  echo "docker already installed: $(docker --version)"
fi

# Allow the deploy user to run docker without sudo (takes effect on next login;
# deploy.sh uses `sudo docker` meanwhile).
sudo usermod -aG docker "$USER" || true

# 1G swap as an OOM safety net for the small RAM.
if ! sudo swapon --show | grep -q /swapfile; then
  echo "adding 1G swap..."
  sudo fallocate -l 1G /swapfile
  sudo chmod 600 /swapfile
  sudo mkswap /swapfile
  sudo swapon /swapfile
  grep -q '/swapfile' /etc/fstab || echo '/swapfile none swap sw 0 0' | sudo tee -a /etc/fstab
else
  echo "swap already present"
fi

mkdir -p "$HOME/app"
echo "== setup done =="
docker --version
sudo docker compose version
