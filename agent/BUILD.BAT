@echo off
rem Builds EDA.COM with NASM (https://www.nasm.us)
nasm -f bin EDA.ASM -o EDA.COM
if errorlevel 1 goto end
echo EDA.COM built.
:end
