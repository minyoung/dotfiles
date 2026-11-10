#!/bin/bash
curl -fsSL https://install.qmk.fm | sh
qmk setup
qmk config user.keyboard=crkbd/rev1
qmk config user.keymap=minyoung
ln -snf "$(pwd)" ${HOME}/qmk_firmware/keyboards/crkbd/keymaps/minyoung
# qmk flash -kb crkbd -km minyoung -bl dfu-split-left
# qmk flash -kb crkbd -km minyoung -bl dfu-split-right
