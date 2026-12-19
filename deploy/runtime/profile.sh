# shellcheck shell=sh
# The account's chosen versions (anvis-use) first on PATH.
# shellcheck source=/dev/null
[ -f "$HOME/.anvis/env" ] && . "$HOME/.anvis/env"
_php=$(echo "${ANVIS_php:-8.3}" | tr -d .)
_node=${ANVIS_node:-22}
_py=${ANVIS_python:-3.12}
mkdir -p "$HOME/.anvis/bin" 2>/dev/null && {
  ln -sfn "/opt/remi/php$_php/root/usr/bin/php" "$HOME/.anvis/bin/php"
  ln -sfn "/usr/bin/python$_py" "$HOME/.anvis/bin/python3"
  ln -sfn "/usr/bin/python$_py" "$HOME/.anvis/bin/python"
  ln -sfn "/usr/bin/pip$_py" "$HOME/.anvis/bin/pip3"
  ln -sfn "/usr/bin/pip$_py" "$HOME/.anvis/bin/pip"
}
export PATH="$HOME/.anvis/bin:$HOME/.local/bin:$HOME/.npm-global/bin:/opt/node/$_node/bin:$PATH"
export NPM_CONFIG_PREFIX="$HOME/.npm-global" GOPATH="$HOME/go" GEM_HOME="$HOME/.gem"
unset _php _node _py
