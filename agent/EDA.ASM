; ============================================================================
;  EDA.COM - Easy DOS Agent, resident part (TSR)
;
;  Lets a program on a modern PC (and through it an AI agent) see and use a
;  DOS machine over Ethernet. The TSR talks to the packet driver directly and
;  carries its own tiny ARP / IPv4 / UDP code, so no TCP/IP stack is needed and
;  it stays small enough for an 8088 XT.
;
;  Build:  nasm -f bin EDA.ASM -o EDA.COM
;
;  Copyright (C) 2026 Daniel Szentmiklosi
;  This program is free software: you can redistribute it and/or modify it
;  under the terms of the GNU General Public License version 3 or later.
;  See LICENSE in the repository root.
; ============================================================================

        cpu     8086
        org     100h

MUXID     equ   0E7h            ; INT 2Fh multiplex id
VER_MAJ   equ   0
VER_MIN   equ   1
PROTO     equ   1               ; protocol version in every packet
RXMAX     equ   1518
MAXPEEK   equ   1400            ; largest PEEK in one reply
MAXKEYS   equ   32              ; largest KEYS request
DEFPORT   equ   6510            ; UDP port
STACKSZ   equ   384
BEACON_TICKS equ 18
SQSIZE    equ   128             ; scan code queue, power of two, < 256
FEEDMAX   equ   24              ; scan codes fed per timer tick at most             ; call-home beacon about once a second

start:  jmp     init

; ----------------------------------------------------------------------------
;  Resident data (offsets are fixed: the uninstaller reads them from the
;  resident copy, which is the same program)
; ----------------------------------------------------------------------------
sig       db    'EDA1'
ready     db    0               ; 1 = accept packets
rx_state  db    0               ; 0 free, 1 driver is filling, 2 full
rx_age    db    0               ; ticks spent in state 1
busy      db    0               ; 1 = timer handler is processing
rx_len    dw    0
req_len   dw    0               ; length of the request payload
old08     dd    0
old2f     dd    0
h_ip      dw    0
h_arp     dw    0
mymac     times 6 db 0
myip      times 4 db 0
myport    dw    0               ; network byte order
ipid      dw    0
dosver    dw    0               ; AL=major AH=minor of INT 21h/30h
rxcount   dw    0
drops     dw    0
txcount   dw    0
namelen   db    5
myname    db    'DOSPC'
          times 11 db 0
r_mac     times 6 db 0          ; requester, replies go here
r_ip      times 4 db 0
r_port    dw    0
save_ss   dw    0
save_sp   dw    0
host_mode db    0               ; 1 = /HOST given: call home with beacons
beacon_due db   0
has_kbc   db    0               ; 1 = AT keyboard controller: SCAN can inject
sq_head   db    0               ; scan code queue (ring of SQSIZE bytes)
sq_tail   db    0
sq        times SQSIZE db 0
have_hmac db    0               ; host MAC known (from ARP)
beacon_cnt db   1
host_ip   times 4 db 0
host_mac  times 6 db 0

; ----------------------------------------------------------------------------
;  Packet driver call. The INT number is patched at install time.
; ----------------------------------------------------------------------------
pkt_call:                       ; DS and ES are kept: driver_info returns
        push    ds              ; its name in DS:SI, and some drivers are
        push    es              ; careless with ES
          db    0CDh
pktvec    db    60h
        pop     es
        pop     ds
        ret

; ----------------------------------------------------------------------------
;  Receiver upcall (far call from the packet driver, at interrupt time).
;  AX=0: CX = length, return ES:DI = buffer or 0:0 to drop.
;  AX=1: the frame has been copied into the buffer.
;  No work is done here; the timer handler processes the frame later.
; ----------------------------------------------------------------------------
receiver:
        or      ax,ax
        jnz     .copied
        cmp     byte [cs:ready],1
        jne     .drop
        cmp     byte [cs:rx_state],0
        jne     .drop
        cmp     cx,RXMAX
        ja      .drop
        cmp     cx,14
        jb      .drop
        mov     [cs:rx_len],cx
        mov     byte [cs:rx_age],0
        mov     byte [cs:rx_state],1
        push    cs
        pop     es
        mov     di,rxbuf
        retf
.drop:
        inc     word [cs:drops]
        xor     di,di
        mov     es,di
        retf
.copied:
        cmp     byte [cs:rx_state],1
        jne     .r
        mov     byte [cs:rx_state],2
        inc     word [cs:rxcount]
.r:     retf

; ----------------------------------------------------------------------------
;  INT 08h: chain to the old handler first, then process a waiting frame
;  if no other hardware interrupt (e.g. the network card's) is in service.
; ----------------------------------------------------------------------------
int08:
        pushf
        call    far [cs:old08]
        push    ax
        xor     ah,ah                           ; AH = 1 if there is work
        cmp     byte [cs:rx_state],1
        jne     .nofill
        inc     byte [cs:rx_age]                ; driver never finished?
        cmp     byte [cs:rx_age],36
        jb      .beat
        mov     byte [cs:rx_state],0
.nofill:
        cmp     byte [cs:rx_state],2
        jne     .beat
        mov     ah,1
.beat:  cmp     byte [cs:host_mode],0           ; time for a beacon?
        je      .keys
        dec     byte [cs:beacon_cnt]
        jnz     .keys
        mov     byte [cs:beacon_cnt],BEACON_TICKS
        mov     byte [cs:beacon_due],1
        mov     ah,1
.keys:  mov     al,[cs:sq_head]                 ; scan codes waiting?
        cmp     al,[cs:sq_tail]
        je      .any
        mov     ah,1
.any:   or      ah,ah
        pop     ax
        jz      .out
.full:
        cmp     byte [cs:busy],0
        jne     .out
        push    ax
        mov     al,0Bh                          ; OCW3: read ISR
        out     20h,al
        in      al,20h
        mov     ah,al
        mov     al,0Ah                          ; back to reading IRR
        out     20h,al
        or      ah,ah
        pop     ax
        jnz     .out
        mov     byte [cs:busy],1
        mov     [cs:save_ss],ss                 ; own stack
        mov     [cs:save_sp],sp
        push    ax
        mov     ax,cs
        mov     ss,ax
        mov     sp,stack_top
        push    bx
        push    cx
        push    dx
        push    si
        push    di
        push    bp
        push    ds
        push    es
        mov     ds,ax
        mov     es,ax
        cld
        sti
        call    work
        cli
        pop     es
        pop     ds
        pop     bp
        pop     di
        pop     si
        pop     dx
        pop     cx
        pop     bx
        mov     ss,[cs:save_ss]                 ; AX was saved on the old stack
        mov     sp,[cs:save_sp]
        sub     sp,2
        pop     ax
        mov     byte [cs:busy],0
.out:   iret

; ----------------------------------------------------------------------------
;  INT 2Fh: installation check. AH=MUXID AL=0 -> AL=FFh BX='DA' ES=segment
; ----------------------------------------------------------------------------
int2f:
        cmp     ah,MUXID
        jne     .chain
        or      al,al
        jnz     .chain
        mov     al,0FFh
        mov     bx,'DA'
        push    cs
        pop     es
        iret
.chain: jmp     far [cs:old2f]

; ----------------------------------------------------------------------------
;  process: handle the frame in rxbuf (DS=ES=CS), then free the buffer
; ----------------------------------------------------------------------------
work:
        cmp     byte [rx_state],2
        jne     .b
        call    process
.b:     cmp     byte [beacon_due],0
        je      .k
        mov     byte [beacon_due],0
        call    beacon
.k:     jmp     feed_keys

process:
        mov     ax,[rxbuf+12]
        cmp     ax,0608h                        ; ARP
        jne     .ip
        call    do_arp
        jmp     short .free
.ip:    cmp     ax,0008h                        ; IPv4
        jne     .free
        call    do_ip
.free:  mov     byte [rx_state],0
        ret

; --- ARP: answer requests for our address -----------------------------------
do_arp:
        cmp     word [rx_len],42
        jb      .r
        cmp     word [rxbuf+16],0008h           ; ptype 0800
        jne     .r
        cmp     byte [host_mode],0              ; learn the host's MAC
        je      .req
        mov     si,rxbuf+28                     ; sender protocol address
        mov     di,host_ip
        mov     cx,2
        repe    cmpsw
        jne     .req
        mov     si,rxbuf+22
        mov     di,host_mac
        movsw
        movsw
        movsw
        mov     byte [have_hmac],1
.req:   cmp     word [rxbuf+20],0100h           ; oper 1 = request
        jne     .r
        mov     si,rxbuf+38                     ; target protocol address
        mov     di,myip
        mov     cx,2
        repe    cmpsw
        jne     .r
        mov     di,txbuf
        mov     si,rxbuf+22                     ; eth dst = sender hw addr
        movsw
        movsw
        movsw
        mov     si,mymac
        movsw
        movsw
        movsw
        mov     ax,0608h
        stosw
        mov     ax,0100h                        ; htype 1
        stosw
        mov     ax,0008h                        ; ptype 0800
        stosw
        mov     ax,0406h                        ; hlen 6, plen 4
        stosw
        mov     ax,0200h                        ; oper 2 = reply
        stosw
        mov     si,mymac
        movsw
        movsw
        movsw
        mov     si,myip
        movsw
        movsw
        mov     si,rxbuf+22
        movsw
        movsw
        movsw
        mov     si,rxbuf+28
        movsw
        movsw
        xor     ax,ax                           ; pad 42 -> 60
        mov     cx,9
        rep     stosw
        mov     cx,60
        call    pkt_send
.r:     ret

; --- IPv4 / UDP -------------------------------------------------------------
do_ip:
        cmp     word [rx_len],42
        jb      ip_ret
        mov     al,[rxbuf+14]
        mov     ah,al
        and     ah,0F0h
        cmp     ah,40h
        jne     ip_ret
        and     al,0Fh
        cmp     al,5
        jb      ip_ret
        mov     bl,al
        xor     bh,bh
        shl     bx,1
        shl     bx,1                            ; header length in bytes
        test    word [rxbuf+20],0FF3Fh          ; MF or fragment offset
        jnz     ip_ret
        cmp     byte [rxbuf+23],17              ; UDP
        jne     ip_ret
        mov     si,rxbuf+30                     ; destination address
        mov     di,myip
        mov     cx,2
        repe    cmpsw
        je      .forus
        cmp     word [rxbuf],0FFFFh             ; or link broadcast
        jne     ip_ret
        cmp     word [rxbuf+2],0FFFFh
        jne     ip_ret
        cmp     word [rxbuf+4],0FFFFh
        jne     ip_ret
.forus:
        lea     si,[bx+rxbuf+14]                ; UDP header
        mov     ax,[si+2]
        cmp     ax,[myport]
        jne     ip_ret
        mov     ax,[si+4]
        xchg    ah,al                           ; UDP length
        cmp     ax,8+6
        jb      ip_ret
        mov     dx,ax
        add     dx,bx
        add     dx,14
        cmp     dx,[rx_len]
        ja      ip_ret
        sub     ax,8
        mov     [req_len],ax
        mov     ax,[si]                         ; requester
        mov     [r_port],ax
        push    si
        mov     si,rxbuf+6
        mov     di,r_mac
        movsw
        movsw
        movsw
        mov     si,rxbuf+26
        movsw
        movsw
        pop     si
        add     si,8                            ; request payload
        cmp     word [si],'ED'
        jne     ip_ret
        cmp     byte [si+2],PROTO
        jne     ip_ret
        mov     di,txbuf+42                     ; reply header
        mov     ax,'ED'
        stosw
        mov     al,PROTO
        stosb
        mov     al,[si+3]
        or      al,80h
        stosb
        mov     ax,[si+4]                       ; sequence number
        stosw
        mov     byte [di],0                     ; status OK
        mov     al,[si+3]
        add     si,6                            ; arguments
        mov     di,txbuf+49                     ; reply data
        cmp     al,1
        je      op_hello
        cmp     al,2
        je      op_video
        cmp     al,3
        je      op_peek
        cmp     al,4
        je      op_keys
        cmp     al,6
        je      op_scan
        mov     byte [txbuf+48],1               ; unknown operation
reply:
        mov     cx,di
        sub     cx,txbuf+42
        call    send_udp
ip_ret: ret

bad_args:
        mov     byte [txbuf+48],2
        mov     di,txbuf+49
        jmp     reply

; HELLO: who are you
op_hello:
        call    hello_data
        jmp     reply

hello_data:                                     ; writes the HELLO data at DI
        mov     al,PROTO
        stosb
        mov     al,VER_MAJ
        stosb
        mov     al,VER_MIN
        stosb
        mov     ax,[dosver]
        stosw
        mov     al,[has_kbc]                    ; flags: bit 0 = call-home mode,
        shl     al,1                            ;        bit 1 = SCAN available
        or      al,[host_mode]
        stosb
        mov     ax,[rxcount]
        stosw
        mov     ax,[drops]
        stosw
        mov     ax,[txcount]
        stosw
        mov     cl,[namelen]
        xor     ch,ch
        mov     al,cl
        stosb
        mov     si,myname
        rep     movsb
        ret

; VIDEO: what the BIOS data area says about the screen
op_video:
        push    ds
        mov     ax,40h
        mov     ds,ax
        mov     al,[49h]                        ; mode
        stosb
        mov     ax,[4Ah]                        ; columns
        stosw
        mov     al,[84h]                        ; rows-1 (0 on old BIOSes)
        stosb
        mov     ax,[4Ch]                        ; page size
        stosw
        mov     ax,[4Eh]                        ; page offset
        stosw
        mov     bl,[62h]                        ; active page
        and     bl,7
        mov     al,bl
        stosb
        xor     bh,bh
        shl     bx,1
        mov     ax,[bx+50h]                     ; cursor col (lo), row (hi)
        stosw
        mov     ax,[63h]                        ; CRTC port: 3B4h mono, 3D4h colour
        stosw
        mov     ax,[60h]                        ; cursor shape
        stosw
        pop     ds
        jmp     reply

; PEEK seg off len: read memory below 1 MB
op_peek:
        cmp     word [req_len],6+6
        jb      bad_args
        mov     bx,[si]                         ; segment
        mov     dx,[si+2]                       ; offset
        mov     cx,[si+4]                       ; length
        cmp     cx,MAXPEEK
        ja      bad_args
        mov     ax,bx
        stosw
        mov     ax,dx
        stosw
        mov     ax,cx
        stosw
        push    ds
        mov     si,dx
        mov     ds,bx
        rep     movsb
        pop     ds
        jmp     reply

; KEYS n, n x (ascii | scan<<8): put keystrokes into the BIOS buffer
op_keys:
        cmp     word [req_len],6+1
        jb      bad_args
        mov     cl,[si]
        xor     ch,ch
        cmp     cx,MAXKEYS
        ja      bad_args
        mov     ax,cx
        shl     ax,1
        add     ax,6+1
        cmp     ax,[req_len]
        ja      bad_args
        inc     si
        push    di
        xor     dx,dx                           ; keys stored
        push    ds
        mov     ax,40h
        mov     ds,ax
        mov     bx,[80h]                        ; buffer start (AT BIOS)
        mov     bp,[82h]                        ; buffer end
        cmp     bx,1Eh
        jb      .xt
        cmp     bp,bx
        jbe     .xt
        cmp     bp,100h
        ja      .xt
        mov     ax,bp
        sub     ax,bx
        cmp     ax,4
        jb      .xt
        test    al,1
        jz      .loop
.xt:    mov     bx,1Eh                          ; classic XT buffer
        mov     bp,3Eh
.loop:  jcxz    .done
        cli
        mov     di,[1Ch]                        ; tail
        lea     ax,[di+2]
        cmp     ax,bp
        jb      .nowrap
        mov     ax,bx
.nowrap:
        cmp     ax,[1Ah]                        ; head: buffer full?
        je      .full
        push    ax
        mov     ax,[cs:si]
        mov     [di],ax
        pop     ax
        mov     [1Ch],ax
        sti
        add     si,2
        inc     dx
        dec     cx
        jmp     short .loop
.full:  sti
.done:  pop     ds
        pop     di
        mov     al,dl
        stosb
        jmp     reply

; SCAN n, n bytes: scan codes (set 1, with E0 prefixes) to type through the
; keyboard controller, so that programs with their own INT 9 handler get them
; too. They are queued here and fed on the following timer ticks.
op_scan:
        cmp     byte [has_kbc],0
        jne     .ok
        mov     byte [txbuf+48],3               ; status 3: no keyboard controller
        jmp     reply
.ok:    cmp     word [req_len],6+1
        jb      .bad
        mov     cl,[si]
        xor     ch,ch
        mov     ax,cx
        add     ax,6+1
        cmp     ax,[req_len]
        ja      .bad
        inc     si
        xor     dx,dx                           ; bytes queued
        mov     bl,[sq_tail]
.q:     jcxz    .done
        mov     al,bl
        inc     al
        and     al,SQSIZE-1
        cmp     al,[sq_head]                    ; full?
        je      .done
        xor     bh,bh
        mov     ah,[si]
        mov     [bx+sq],ah
        mov     bl,al
        inc     si
        inc     dx
        dec     cx
        jmp     short .q
.done:  mov     [sq_tail],bl
        mov     al,dl
        stosb
        mov     al,[sq_head]                    ; free space left
        sub     al,bl
        dec     al
        and     al,SQSIZE-1
        stosb
        jmp     reply
.bad:   jmp     bad_args

; feed_keys: give queued scan codes to the keyboard controller (command D2h:
; "write keyboard output buffer"). Each one raises IRQ 1 like a real key; the
; next one waits until INT 9 has read it.
feed_keys:
        cmp     byte [has_kbc],0
        je      .r
        mov     cx,FEEDMAX
.next:  mov     bl,[sq_head]
        cmp     bl,[sq_tail]
        je      .r
        call    kbc_idle                        ; nothing in or out
        jc      .r
        cli
        mov     al,0D2h
        out     64h,al
        call    kbc_inwait
        xor     bh,bh
        mov     al,[bx+sq]
        out     60h,al
        sti
        inc     bl
        and     bl,SQSIZE-1
        mov     [sq_head],bl
        call    kbc_outwait                     ; let INT 9 take it
        jc      .r
        loop    .next
.r:     ret

kbc_idle:                                       ; CF=1 if the controller stays busy
        push    cx
        mov     cx,4000
.w:     in      al,64h
        test    al,3                            ; output full or input full
        jz      .ok
        loop    .w
        pop     cx
        stc
        ret
.ok:    pop     cx
        clc
        ret

kbc_inwait:                                     ; wait for the input buffer to empty
        push    cx
        mov     cx,4000
.w:     in      al,64h
        test    al,2
        loopnz  .w
        pop     cx
        ret

kbc_outwait:                                    ; wait until the byte is there, then
        push    cx                              ; until INT 9 has read port 60h (the
        mov     cx,8000                         ; controller, or an emulator, may take
.s:     in      al,64h                          ; a while to show it)
        test    al,1
        jnz     .there
        loop    .s
        pop     cx                              ; never showed up: count it as read
        clc
        ret
.there: mov     cx,8000
.w:     in      al,64h
        test    al,1
        jz      .ok
        loop    .w
        pop     cx
        stc
        ret
.ok:    pop     cx
        clc
        ret

; ----------------------------------------------------------------------------
;  beacon: call-home mode. Ask for the host's MAC with ARP until it is known,
;  then send a BEACON (operation 85h, HELLO data) to host:port. The host
;  answers through the same path, which also works behind NAT (86Box SLiRP).
; ----------------------------------------------------------------------------
beacon:
        cmp     byte [have_hmac],0
        jne     .send
        mov     di,txbuf                        ; ARP request
        mov     ax,0FFFFh
        stosw
        stosw
        stosw
        mov     si,mymac
        movsw
        movsw
        movsw
        mov     ax,0608h
        stosw
        mov     ax,0100h
        stosw
        mov     ax,0008h
        stosw
        mov     ax,0406h
        stosw
        mov     ax,0100h                        ; oper 1 = request
        stosw
        mov     si,mymac
        movsw
        movsw
        movsw
        mov     si,myip
        movsw
        movsw
        xor     ax,ax                           ; target hw address unknown
        stosw
        stosw
        stosw
        mov     si,host_ip
        movsw
        movsw
        xor     ax,ax
        mov     cx,9
        rep     stosw
        mov     cx,60
        jmp     pkt_send
.send:
        mov     si,host_mac
        mov     di,r_mac
        movsw
        movsw
        movsw
        mov     si,host_ip
        movsw                                   ; r_ip follows r_mac
        movsw
        mov     ax,[myport]                     ; r_port
        stosw
        mov     di,txbuf+42
        mov     ax,'ED'
        stosw
        mov     ax,(85h << 8) | PROTO
        stosw
        xor     ax,ax                           ; sequence 0, status OK
        stosw
        stosb
        call    hello_data
        mov     cx,di
        sub     cx,txbuf+42
        jmp     send_udp

; ----------------------------------------------------------------------------
;  send_udp: CX = payload length (payload already at txbuf+42)
; ----------------------------------------------------------------------------
send_udp:
        push    cx
        mov     di,txbuf
        mov     si,r_mac
        movsw
        movsw
        movsw
        mov     si,mymac
        movsw
        movsw
        movsw
        mov     ax,0008h
        stosw
        mov     ax,0045h                        ; version 4, IHL 5, TOS 0
        stosw
        mov     ax,cx
        add     ax,28
        xchg    ah,al
        stosw
        mov     ax,[ipid]
        inc     word [ipid]
        xchg    ah,al
        stosw
        xor     ax,ax                           ; no fragmentation
        stosw
        mov     ax,1140h                        ; TTL 64, protocol 17
        stosw
        xor     ax,ax                           ; checksum, filled below
        stosw
        mov     si,myip
        movsw
        movsw
        mov     si,r_ip
        movsw
        movsw
        push    di
        mov     si,txbuf+14
        mov     cx,10
        xor     dx,dx
.cs:    lodsw
        add     dx,ax
        adc     dx,0
        loop    .cs
        not     dx
        mov     [txbuf+24],dx
        pop     di
        mov     ax,[myport]
        stosw
        mov     ax,[r_port]
        stosw
        pop     cx
        mov     ax,cx
        add     ax,8
        xchg    ah,al
        stosw
        xor     ax,ax                           ; no UDP checksum
        stosw
        add     cx,42
        cmp     cx,60
        jae     .send
        mov     di,cx
        add     di,txbuf
        mov     ax,60
        sub     ax,cx
        mov     cx,ax
        xor     al,al
        rep     stosb
        mov     cx,60
.send:  inc     word [txcount]
; fall through
pkt_send:                                       ; CX = frame length
        mov     si,txbuf
        mov     ah,4
        call    pkt_call
        ret

; ----------------------------------------------------------------------------
;  Buffers and stack (resident)
; ----------------------------------------------------------------------------
        align   2
rxbuf     times RXMAX+2 db 0
txbuf     times RXMAX+2 db 0
stack     times STACKSZ db 0
stack_top:
resident_end:

RESPARAS  equ   (resident_end - $$ + 100h + 15) / 16

; ============================================================================
;  Transient part: everything below is dropped when the TSR stays resident
; ============================================================================

init:
        cld
        mov     dx,msg_banner
        call    print
        call    parse_cmdline
        jc      usage
        cmp     byte [opt_help],0
        jne     usage

        mov     ax,MUXID*256                    ; already installed?
        xor     bx,bx
        int     2Fh
        cmp     al,0FFh
        jne     .notinst
        cmp     bx,'DA'
        jne     .notinst
        cmp     byte [opt_u],0
        jne     uninstall
        mov     dx,msg_already
        jmp     fail
.notinst:
        cmp     byte [opt_u],0
        je      .install
        mov     dx,msg_notinst
        jmp     fail

.install:
        call    read_mtcp_cfg
        cmp     byte [ip_set],0
        jne     .haveip
        mov     dx,msg_noip
        jmp     fail
.haveip:
        cmp     byte [host_mode],0
        jne     .chkhost
        cmp     word [myip],000Ah               ; 10.0.2.x = 86Box SLiRP:
        jne     .hostok                         ; the PC is 10.0.2.2
        cmp     byte [myip+2],2
        jne     .hostok
        mov     word [host_ip],000Ah
        mov     word [host_ip+2],0202h
        mov     byte [host_mode],1
        jmp     short .hostok
.chkhost:
        mov     ax,[host_ip]                    ; /HOST: must not be our own address
        cmp     ax,[myip]
        jne     .hostok
        mov     ax,[host_ip+2]
        cmp     ax,[myip+2]
        jne     .hostok
        mov     dx,msg_hostself
        jmp     fail
.hostok:
        call    find_pktdrv
        jnc     .havedrv
        mov     dx,msg_nodrv
        jmp     fail
.havedrv:
        mov     ah,30h
        int     21h
        mov     [dosver],ax

        cmp     byte [kbd_bios],0               ; keyboard controller?
        jne     .nokbc
        push    es
        mov     ax,0F000h
        mov     es,ax
        mov     al,[es:0FFFEh]                  ; BIOS model byte
        pop     es
        cmp     al,0FFh                         ; PC
        je      .nokbc
        cmp     al,0FEh                         ; XT
        je      .nokbc
        cmp     al,0FBh                         ; XT
        je      .nokbc
        cmp     al,0FDh                         ; PCjr
        je      .nokbc
        mov     byte [has_kbc],1
.nokbc:

        mov     ax,01FFh                        ; driver_info
        xor     bx,bx
        call    pkt_call
        jc      .drvbad
        cmp     ch,1                            ; DIX Ethernet
        je      .drvok
.drvbad:
        mov     dx,msg_notether
        jmp     fail
.drvok:
        mov     si,type_ip
        call    access_type
        jnc     .h1
        mov     dx,msg_access
        jmp     fail
.h1:    mov     [h_ip],ax
        mov     si,type_arp
        call    access_type
        jnc     .h2
        mov     bx,[h_ip]
        mov     ah,3
        call    pkt_call
        mov     dx,msg_access
        jmp     fail
.h2:    mov     [h_arp],ax

        mov     ah,6                            ; get_address
        mov     bx,[h_ip]
        push    cs
        pop     es
        mov     di,mymac
        mov     cx,6
        call    pkt_call

        mov     ax,3508h                        ; hook INT 08h and 2Fh
        int     21h
        mov     [old08],bx
        mov     [old08+2],es
        mov     ax,352Fh
        int     21h
        mov     [old2f],bx
        mov     [old2f+2],es
        mov     dx,int08
        mov     ax,2508h
        int     21h
        mov     dx,int2f
        mov     ax,252Fh
        int     21h

        mov     es,[2Ch]                        ; free the environment
        mov     ah,49h
        int     21h
        mov     word [2Ch],0

        call    print_status
        mov     byte [ready],1
        mov     dx,RESPARAS
        mov     ax,3100h
        int     21h

; --- AGENT /U ---------------------------------------------------------------
uninstall:                                      ; ES = resident segment
        mov     [res_seg],es
        mov     ax,3508h
        int     21h
        mov     ax,es
        cmp     ax,[res_seg]
        jne     .cant
        mov     ax,352Fh
        int     21h
        mov     ax,es
        cmp     ax,[res_seg]
        jne     .cant
        mov     es,[res_seg]
        mov     byte [es:ready],0
        mov     al,[es:pktvec]
        mov     [pktvec],al
        push    ds                              ; restore vectors
        lds     dx,[es:old08]
        mov     ax,2508h
        int     21h
        pop     ds
        push    ds
        lds     dx,[es:old2f]
        mov     ax,252Fh
        int     21h
        pop     ds
        mov     bx,[es:h_ip]                    ; release_type
        mov     ah,3
        call    pkt_call
        mov     es,[res_seg]
        mov     bx,[es:h_arp]
        mov     ah,3
        call    pkt_call
        mov     es,[res_seg]
        mov     ah,49h
        int     21h
        mov     dx,msg_removed
        call    print
        mov     ax,4C00h
        int     21h
.cant:
        mov     dx,msg_cant
        jmp     fail

usage:
        mov     dx,msg_usage
        call    print
        mov     ax,4C01h
        int     21h

fail:                                           ; DX = message
        call    print
        mov     ax,4C01h
        int     21h

; --- packet driver helpers --------------------------------------------------
access_type:                                    ; SI = 2-byte type
        mov     ax,0201h                        ; access_type, class 1
        mov     bx,0FFFFh                       ; any type of card
        xor     dl,dl
        mov     cx,2
        push    cs
        pop     es
        mov     di,receiver
        call    pkt_call
        ret

find_pktdrv:                                    ; CF=1 if none
        cmp     byte [int_set],0
        je      .scan
        mov     al,[pktvec]
        call    check_vec
        ret
.scan:  mov     al,60h
.next:  push    ax
        call    check_vec
        pop     ax
        jnc     .found
        inc     al
        cmp     al,80h
        jbe     .next
        stc
        ret
.found: mov     [pktvec],al
        clc
        ret

check_vec:                                      ; AL = vector, CF=1 if no driver
        mov     ah,35h
        int     21h
        lea     di,[bx+3]
        mov     si,pkt_sig
        mov     cx,8
        repe    cmpsb
        je      .yes
        stc
        ret
.yes:   clc
        ret

; --- command line -----------------------------------------------------------
parse_cmdline:                                  ; CF=1 on a bad option
        mov     si,81h
        mov     cl,[80h]
        xor     ch,ch
        mov     bx,cx
        mov     byte [bx+81h],0
        call    upcase_z
.loop:  call    skip_sp
        lodsb
        or      al,al
        jz      .ok
        cmp     al,'/'
        je      .opt
        cmp     al,'-'
        je      .opt
        stc
        ret
.opt:   mov     di,k_ip
        call    match
        jnc     .ip
        mov     di,k_name
        call    match
        jnc     .name
        mov     di,k_port
        call    match
        jnc     .port
        mov     di,k_int
        call    match
        jnc     .int
        mov     di,k_host
        call    match
        jnc     .host
        mov     di,k_kbdbios
        call    match
        jnc     .kbdbios
        lodsb
        cmp     al,'U'
        je      .u
        cmp     al,'?'
        je      .help
        cmp     al,'H'
        je      .help
        stc
        ret
.u:     mov     byte [opt_u],1
        jmp     .loop
.help:  mov     byte [opt_help],1
        jmp     .loop
.ip:    mov     di,myip
        call    parse_ip
        jc      .bad
        mov     byte [ip_set],1
        jmp     .loop
.name:  call    take_name
        mov     byte [name_set],1
        jmp     .loop
.port:  call    parse_dec
        jc      .bad
        or      ax,ax
        jz      .bad
        xchg    ah,al
        mov     [myport],ax
        mov     byte [port_set],1
        jmp     .loop
.kbdbios:
        mov     byte [kbd_bios],1
        jmp     .loop
.host:  mov     di,host_ip
        call    parse_ip
        jc      .bad
        mov     byte [host_mode],1
        jmp     .loop
.int:   call    parse_hex
        jc      .bad
        mov     [pktvec],al
        mov     byte [int_set],1
        jmp     .loop
.bad:   stc
        ret
.ok:    cmp     byte [port_set],0
        jne     .pdone
        mov     word [myport],((DEFPORT & 0FFh) << 8) | (DEFPORT >> 8)
.pdone: clc
        ret

match:                                          ; DI = keyword (0-term); CF=0 and SI past it if SI starts with it
        push    si
.m:     mov     al,[di]
        or      al,al
        jz      .yes
        cmp     al,[si]
        jne     .no
        inc     si
        inc     di
        jmp     short .m
.yes:   add     sp,2
        clc
        ret
.no:    pop     si
        stc
        ret

skip_sp:
        cmp     byte [si],' '
        je      .s
        cmp     byte [si],9
        je      .s
        ret
.s:     inc     si
        jmp     short skip_sp

upcase_z:                                       ; uppercase the 0-terminated string at SI
        push    si
.u:     mov     al,[si]
        or      al,al
        jz      .d
        cmp     al,'a'
        jb      .n
        cmp     al,'z'
        ja      .n
        sub     byte [si],20h
.n:     inc     si
        jmp     short .u
.d:     pop     si
        ret

take_name:                                      ; copy up to 15 printable chars to myname
        mov     di,myname
        xor     cx,cx
.t:     mov     al,[si]
        cmp     al,' '
        jbe     .d
        cmp     cx,15
        jae     .skip
        mov     [di],al
        inc     di
        inc     cx
.skip:  inc     si
        jmp     short .t
.d:     mov     [namelen],cl
        ret

parse_dec:                                      ; SI -> AX, CF=1 if no digits or > 65535
        xor     ax,ax
        xor     cx,cx                           ; digit count
.d:     mov     bl,[si]
        sub     bl,'0'
        cmp     bl,9
        ja      .end
        mov     dx,10
        mul     dx
        jc      .bad
        xor     bh,bh
        add     ax,bx
        jc      .bad
        inc     si
        inc     cx
        jmp     short .d
.end:   jcxz    .bad
        clc
        ret
.bad:   stc
        ret

parse_hex:                                      ; SI -> AL (accepts 0X prefix and H suffix)
        cmp     word [si],'0X'
        jne     .h
        add     si,2
.h:     xor     dx,dx
        xor     cx,cx
.d:     mov     al,[si]
        cmp     al,'0'
        jb      .end
        cmp     al,'9'
        jbe     .dig
        cmp     al,'A'
        jb      .end
        cmp     al,'F'
        ja      .end
        sub     al,'A'-10
        jmp     short .add
.dig:   sub     al,'0'
.add:   push    cx
        mov     cl,4
        shl     dx,cl
        pop     cx
        or      dl,al
        inc     si
        inc     cx
        jmp     short .d
.end:   cmp     byte [si],'H'
        jne     .chk
        inc     si
.chk:   jcxz    .bad
        or      dh,dh
        jnz     .bad
        mov     al,dl
        clc
        ret
.bad:   stc
        ret

parse_ip:                                       ; SI -> 4 bytes at DI, CF=1 on error
        mov     bp,4
.o:     push    di
        call    parse_dec
        pop     di
        jc      .bad
        cmp     ax,255
        ja      .bad
        mov     [di],al
        inc     di
        dec     bp
        jz      .ok
        cmp     byte [si],'.'
        jne     .bad
        inc     si
        jmp     short .o
.ok:    clc
        ret
.bad:   stc
        ret

; --- mTCP configuration file (MTCPCFG): IPADDR, HOSTNAME, PACKETINT -------
read_mtcp_cfg:
        mov     si,k_env                        ; MTCPCFG= (mTCP)
        mov     cx,8
        call    find_env
        jnc     .found
        mov     si,k_env2                       ; MTCP_CFG= (accepted too)
        mov     cx,9
        call    find_env
        jnc     .found
        push    cs
        pop     es
        ret
.found: mov     si,di                           ; ES:SI = path
        mov     di,cfgpath
        mov     cx,79
.cp:    mov     al,[es:si]
        or      al,al
        jz      .cpd
        mov     [di],al
        inc     si
        inc     di
        loop    .cp
.cpd:   mov     byte [di],0
        push    cs
        pop     es
        mov     ax,3D00h
        mov     dx,cfgpath
        int     21h
        jc      .r
        mov     bx,ax
        mov     ah,3Fh
        mov     cx,CFGMAX
        mov     dx,cfgbuf
        int     21h
        pushf
        push    ax
        mov     ah,3Eh
        int     21h
        pop     cx
        popf
        jc      .r
        mov     bx,cx
        mov     byte [bx+cfgbuf],0
        mov     si,cfgbuf
        call    upcase_z
.line:  call    skip_sp
        cmp     byte [si],0
        je      .r
        mov     di,k_ipaddr
        call    match
        jc      .l2
        call    skip_sp
        cmp     byte [ip_set],0
        jne     .eol
        mov     di,myip
        call    parse_ip
        jc      .eol
        mov     byte [ip_set],1
        jmp     short .eol
.l2:    mov     di,k_hostname
        call    match
        jc      .l3
        call    skip_sp
        cmp     byte [name_set],0
        jne     .eol
        call    take_name
        mov     byte [name_set],1
        jmp     short .eol
.l3:    mov     di,k_packetint
        call    match
        jc      .eol
        call    skip_sp
        cmp     byte [int_set],0
        jne     .eol
        call    parse_hex
        jc      .eol
        mov     [pktvec],al
        mov     byte [int_set],1
.eol:   lodsb                                   ; to the next line
        or      al,al
        jz      .r
        cmp     al,10
        jne     .eol
        jmp     short .line
.r:     ret

; find_env: DS:SI = "NAME=", CX = its length. CF=0 and ES:DI = value if found.
find_env:
        mov     es,[2Ch]
        xor     di,di
.var:   cmp     byte [es:di],0
        je      .none
        push    si
        push    di
        push    cx
        repe    cmpsb
        pop     cx
        je      .hit
        pop     di
        pop     si
.skip:  inc     di
        cmp     byte [es:di-1],0
        jne     .skip
        jmp     short .var
.hit:   add     sp,4                            ; DI now points after "NAME="
        clc
        ret
.none:  stc
        ret

; --- output -----------------------------------------------------------------
print:  mov     ah,9
        int     21h
        ret

putc:   mov     dl,al
        mov     ah,2
        int     21h
        ret

print_dec8:                                     ; AL
        xor     ah,ah
        mov     bl,100
        div     bl
        mov     bh,ah
        or      al,al
        jz      .t
        add     al,'0'
        call    putc
        mov     al,bh
        xor     ah,ah
        mov     bl,10
        div     bl
        add     al,'0'
        push    ax
        call    putc
        pop     ax
        mov     al,ah
        jmp     short .one
.t:     mov     al,bh
        xor     ah,ah
        mov     bl,10
        div     bl
        or      al,al
        jz      .u
        add     al,'0'
        push    ax
        call    putc
        pop     ax
.u:     mov     al,ah
.one:   add     al,'0'
        jmp     putc

print_dec16:                                    ; AX
        mov     bx,10
        xor     cx,cx
.d:     xor     dx,dx
        div     bx
        push    dx
        inc     cx
        or      ax,ax
        jnz     .d
.p:     pop     ax
        add     al,'0'
        push    cx
        call    putc
        pop     cx
        loop    .p
        ret

print_hex8:                                     ; AL
        push    ax
        mov     cl,4
        shr     al,cl
        call    .nib
        pop     ax
        and     al,0Fh
.nib:   add     al,'0'
        cmp     al,'9'
        jbe     .o
        add     al,7
.o:     jmp     putc

print_status:
        mov     dx,msg_ip
        call    print
        mov     si,myip
        mov     cx,4
.o:     lodsb
        push    cx
        push    si
        call    print_dec8
        pop     si
        pop     cx
        cmp     cx,1
        je      .od
        mov     al,'.'
        push    cx
        push    si
        call    putc
        pop     si
        pop     cx
.od:    loop    .o
        mov     dx,msg_port
        call    print
        mov     ax,[myport]
        xchg    ah,al
        call    print_dec16
        mov     dx,msg_name
        call    print
        mov     si,myname
        mov     cl,[namelen]
        xor     ch,ch
        jcxz    .nd
.n:     lodsb
        push    cx
        push    si
        call    putc
        pop     si
        pop     cx
        loop    .n
.nd:    mov     dx,msg_drv
        call    print
        mov     al,[pktvec]
        call    print_hex8
        mov     dx,msg_drv2
        call    print
        cmp     byte [host_mode],0
        je      .nh
        mov     dx,msg_host
        call    print
        mov     si,host_ip
        call    print_ip
        mov     dx,msg_crlf
        call    print
.nh:    ret

print_ip:                                       ; SI = 4 bytes
        mov     cx,4
.o:     lodsb
        push    cx
        push    si
        call    print_dec8
        pop     si
        pop     cx
        cmp     cx,1
        je      .od
        mov     al,'.'
        push    cx
        push    si
        call    putc
        pop     si
        pop     cx
.od:    loop    .o
        ret

; --- transient data ---------------------------------------------------------
opt_u     db    0
opt_help  db    0
ip_set    db    0
name_set  db    0
port_set  db    0
int_set   db    0
res_seg   dw    0
type_ip   db    08h,00h
type_arp  db    08h,06h
pkt_sig   db    'PKT DRVR'
k_ip      db    'IP:',0
k_name    db    'NAME:',0
k_port    db    'PORT:',0
k_int     db    'INT:',0
k_host    db    'HOST:',0
k_kbdbios db    'KBD:BIOS',0
kbd_bios  db    0
k_env     db    'MTCPCFG='
k_env2    db    'MTCP_CFG='
k_ipaddr  db    'IPADDR',0
k_hostname db   'HOSTNAME',0
k_packetint db  'PACKETINT',0

msg_banner  db  'Easy DOS Agent 0.1  (C) 2026 Daniel Szentmiklosi, GPLv3',13,10,'$'
msg_usage   db  'Usage: EDA [/IP:a.b.c.d] [/NAME:name] [/PORT:n] [/INT:60] [/HOST:a.b.c.d] [/KBD:BIOS] [/U]',13,10
            db  '  Without /IP the address, name and packet driver INT are read',13,10
            db  '  from the mTCP configuration file (MTCPCFG), e.g. after DHCP.',13,10
            db  '  /HOST:a.b.c.d calls home to that PC (behind NAT). With 86Box SLiRP (10.0.2.x)',13,10
            db  '  this is automatic: the PC is 10.0.2.2.',13,10
            db  '  /KBD:BIOS types only through the BIOS buffer (no keyboard controller).',13,10
            db  '  /U removes the agent from memory.',13,10,'$'
msg_already db  'The agent is already installed. Use EDA /U to remove it.',13,10,'$'
msg_notinst db  'The agent is not installed.',13,10,'$'
msg_noip    db  'No IP address. Give /IP:a.b.c.d or set MTCPCFG (run DHCP first).',13,10,'$'
msg_nodrv   db  'No packet driver found (INT 60h-80h). Load the card',27h,'s packet driver first.',13,10,'$'
msg_notether db 'The packet driver is not an Ethernet driver.',13,10,'$'
msg_access  db  'The packet driver refused the IP or ARP type (already in use?).',13,10,'$'
msg_cant    db  'Cannot remove: another program has hooked INT 08h or 2Fh after the agent.',13,10,'$'
msg_removed db  'Agent removed from memory.',13,10,'$'
msg_ip      db  'Listening on $'
msg_port    db  ' UDP port $'
msg_name    db  ', name $'
msg_drv     db  ', packet driver INT $'
msg_drv2    db  'h',13,10,'$'
msg_host    db  'Calling home to $'
msg_hostself db 'The /HOST: address is this machine',27h,'s own address. Give the PC',27h,'s address',13,10
            db  '(with 86Box SLiRP it is 10.0.2.2, and EDA uses it without /HOST:).',13,10,'$'
msg_crlf    db  13,10,'$'

cfgpath   times 80 db 0
CFGMAX    equ   32000                 ; mTCP files with many comments; DHCP writes at the end
cfgbuf:                                         ; file buffer, beyond the end of the program
