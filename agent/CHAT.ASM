; ============================================================================
;  CHAT.COM - talk to the AI through the Easy DOS Agent (EDA must be loaded)
;  Type a line and press Enter; the answer appears below. Empty line or Esc
;  while waiting: quit. nasm -f bin CHAT.ASM -o CHAT.COM
;  Copyright (C) 2026 Daniel Szentmiklosi. GPLv3, see LICENSE.
; ============================================================================
        cpu     8086
        org     100h
MUXID   equ     0E7h

start:  mov     ax,MUXID*256
        xor     bx,bx
        int     2Fh
        cmp     al,0FFh
        jne     noagent
        cmp     bx,'DA'
        jne     noagent
        mov     dx,m_hello
        call    print
        mov     ax,MUXID*256+3                  ; is the AI listening? (older
        int     2Fh                             ; agents leave AL=3)
        cmp     al,1
        je      again
        mov     dx,m_deaf
        call    print
again:  mov     dx,m_you
        call    print
        mov     byte [inbuf],200
        mov     dx,inbuf
        mov     ah,0Ah
        int     21h
        mov     dx,m_crlf
        call    print
        mov     cl,[inbuf+1]
        xor     ch,ch
        jcxz    quit
        mov     si,inbuf+2
        mov     ax,MUXID*256+1                  ; put the message in the mailbox
        int     2Fh
        mov     dx,m_wait
        call    print
.poll:  int     28h                             ; DOS idle: let the agent work
        mov     ah,1                            ; Esc: stop waiting
        int     16h
        jz      .nokey
        xor     ah,ah
        int     16h
        cmp     al,27
        je      quit
.nokey: push    cs
        pop     es
        mov     di,outbuf
        mov     ax,MUXID*256+2
        int     2Fh
        cmp     al,1
        jne     .poll
        mov     dx,m_cr                         ; overwrite "waiting..."
        call    print
        mov     si,outbuf                       ; print the answer, LF -> CR LF
.out:   jcxz    .done
        lodsb
        cmp     al,10
        jne     .ch
        push    ax
        mov     dl,13
        mov     ah,2
        int     21h
        pop     ax
.ch:    mov     dl,al
        mov     ah,2
        int     21h
        dec     cx
        jmp     short .out
.done:  mov     dx,m_crlf
        call    print
        jmp     again
quit:   mov     ax,4C00h
        int     21h
noagent:
        mov     dx,m_noagent
        call    print
        mov     ax,4C01h
        int     21h
print:  mov     ah,9
        int     21h
        ret

m_hello   db    'Chat with the AI through the Easy DOS Agent. Empty line: quit, Esc: stop waiting.',13,10
          db    13,10,'$'
m_deaf    db    'The AI is not listening now. Ask it on the PC: "watch the DOS machine".',13,10,13,10,'$'
m_you     db    'You> $'
m_wait    db    'Waiting for the answer...$'
m_cr      db    13,'                          ',13,'$'
m_crlf    db    13,10,'$'
m_noagent db    'The Easy DOS Agent (EDA.COM) is not loaded.',13,10,'$'
inbuf     times 203 db 0
outbuf:
