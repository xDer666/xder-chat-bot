import type { SVGProps } from "react";

/** 首页专用的 Q 版海洋伙伴。聊天页继续使用真实头像，首页只用这枚可缩放的手绘贴纸。 */
export function HomeSticker({ className, ...props }: SVGProps<SVGSVGElement>) {
  return (
    <svg
      className={className}
      viewBox="0 0 320 360"
      fill="none"
      xmlns="http://www.w3.org/2000/svg"
      aria-hidden="true"
      focusable="false"
      {...props}
    >
      <defs>
        <linearGradient id="home-hair" x1="91" y1="53" x2="225" y2="210" gradientUnits="userSpaceOnUse">
          <stop stopColor="#75D3DF" />
          <stop offset=".52" stopColor="#3A9DB8" />
          <stop offset="1" stopColor="#275A91" />
        </linearGradient>
        <linearGradient id="home-hoodie" x1="117" y1="234" x2="215" y2="339" gradientUnits="userSpaceOnUse">
          <stop stopColor="#8AD6D2" />
          <stop offset="1" stopColor="#328D9E" />
        </linearGradient>
      </defs>

      <path d="M44 274c15-56 51-89 105-97 58-9 111 18 128 67 13 38-5 78-47 94-49 19-145 16-181-11-15-11-15-31-5-53Z" fill="#D8F3F6" stroke="#233C59" strokeWidth="4" strokeLinejoin="round" />
      <path d="M62 276c18-36 43-54 78-60 45-8 86 7 108 35-35-12-67-9-99 7-28 14-55 22-87 18Z" fill="#EFF8FC" opacity=".88" />

      <g opacity=".9">
        <circle cx="46" cy="111" r="13" fill="#FFF" stroke="#8BCDD5" strokeWidth="3" />
        <circle cx="278" cy="135" r="9" fill="#FFF" stroke="#8BCDD5" strokeWidth="3" />
        <circle cx="258" cy="82" r="5" fill="#F7C766" />
        <path d="m72 67 4 9 10 1-8 7 2 10-8-5-9 5 2-10-7-7 10-1 4-9Z" fill="#F7C766" stroke="#233C59" strokeWidth="2" strokeLinejoin="round" />
      </g>

      <path d="M100 219c-22-10-34-29-32-52 2-25 14-46 35-61 17-13 37-20 61-20 57 0 96 35 96 94 0 31-12 53-34 68l-14-19-98 8-14-18Z" fill="url(#home-hair)" stroke="#233C59" strokeWidth="5" strokeLinejoin="round" />
      <path d="M128 196c-23-8-36-24-37-45-1-27 12-46 37-58 25-12 59-10 84 5 18 11 29 29 29 52 0 32-18 54-47 64-23 8-44 7-66-1Z" fill="#FFE9DE" stroke="#233C59" strokeWidth="4" strokeLinejoin="round" />

      <path d="M94 125c11-39 42-61 80-61 30 0 60 13 75 37-20-7-37-6-52 2-15 8-27 17-39 28-15-12-34-17-64-6Z" fill="url(#home-hair)" stroke="#233C59" strokeWidth="5" strokeLinejoin="round" />
      <path d="M118 113c12-16 27-25 44-27-6 13-4 26 5 38-20-7-35-9-49-11Z" fill="#4BAFC2" stroke="#233C59" strokeWidth="3.5" strokeLinejoin="round" />
      <path d="M184 90c20 1 38 10 51 25-12-1-24 4-34 15-6-15-12-27-17-40Z" fill="#3A92B1" stroke="#233C59" strokeWidth="3.5" strokeLinejoin="round" />
      <path d="M103 128c8-9 17-14 28-17M227 121c-8-8-17-12-27-13" stroke="#A6E4EA" strokeWidth="4" strokeLinecap="round" opacity=".9" />

      <g fill="#233C59">
        <ellipse cx="142" cy="148" rx="12" ry="16" />
        <ellipse cx="202" cy="148" rx="12" ry="16" />
      </g>
      <g fill="#FFF">
        <ellipse cx="138" cy="143" rx="4.5" ry="6" />
        <circle cx="148" cy="153" r="2.2" />
        <ellipse cx="198" cy="143" rx="4.5" ry="6" />
        <circle cx="208" cy="153" r="2.2" />
      </g>
      <path d="M128 170c7 5 14 6 21 2M194 172c7 4 14 3 20-2" stroke="#E98E91" strokeWidth="4" strokeLinecap="round" opacity=".62" />
      <path d="M164 177c5 4 11 4 16 0" stroke="#233C59" strokeWidth="3.5" strokeLinecap="round" />

      <path d="M114 222c-6 22-4 39 5 54 20 32 71 45 105 20 20-15 27-37 17-65-17-13-36-20-57-21-25-1-49 3-70 12Z" fill="url(#home-hoodie)" stroke="#233C59" strokeWidth="5" strokeLinejoin="round" />
      <path d="M129 220c17 11 48 13 70 1l-8-17c-17 7-38 8-55 1l-7 15Z" fill="#B3E6E1" stroke="#233C59" strokeWidth="3.5" strokeLinejoin="round" />
      <path d="M115 243c-14 1-25 11-28 22 13 2 25-2 33-12M226 241c14 2 24 12 26 23-14 1-25-4-32-14" fill="#8BD7D3" stroke="#233C59" strokeWidth="4" strokeLinejoin="round" />
      <path d="M153 248c10 7 22 8 34 0M153 275c12 7 23 7 35 0" stroke="#2B7A91" strokeWidth="3.5" strokeLinecap="round" opacity=".8" />
      <path d="M145 303c11 5 23 7 35 6" stroke="#F7C766" strokeWidth="5" strokeLinecap="round" />

      <path d="M52 229c-16-4-27-14-31-27 17-3 31 2 41 14" fill="#67C4CF" stroke="#233C59" strokeWidth="4" strokeLinejoin="round" />
      <path d="M270 220c16-3 27-12 33-25-16-5-31-1-42 11" fill="#67C4CF" stroke="#233C59" strokeWidth="4" strokeLinejoin="round" />
      <path d="M28 203c-9-9-11-20-7-30 13 5 20 15 20 27M292 196c8-9 10-19 6-29-13 5-19 15-19 26" fill="#3A9DB8" stroke="#233C59" strokeWidth="3.5" strokeLinejoin="round" />

      <path d="M269 286c13-11 25-10 34 2-10 9-21 11-34 7" fill="#EE8E86" stroke="#233C59" strokeWidth="3" strokeLinejoin="round" />
      <circle cx="282" cy="288" r="2.5" fill="#FFF" />
    </svg>
  );
}
