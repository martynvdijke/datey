class UpcomingEvent {
  final int id;

  /// Null for group events (and events without a person owner).
  final int? personId;
  final String personName;
  final String? personPhotoUrl;
  final int? groupId;
  final String? groupName;
  final String type; // birthday, anniversary, etc
  final String description;
  final String date; // YYYY-MM-DD
  final int daysRemaining;
  final int? turningAge;
  final int? yearsTogether;
  final int? yearsSince;
  final String? yearsSinceText;
  final String calendarSystem; // gregorian|lunar
  final String? lunarLabel;
  final bool isLeapMonth;
  final bool isMilestone;
  final String? milestoneLabel;

  const UpcomingEvent({
    required this.id,
    this.personId,
    required this.personName,
    this.personPhotoUrl,
    this.groupId,
    this.groupName,
    required this.type,
    required this.description,
    required this.date,
    required this.daysRemaining,
    this.turningAge,
    this.yearsTogether,
    this.yearsSince,
    this.yearsSinceText,
    required this.calendarSystem,
    this.lunarLabel,
    required this.isLeapMonth,
    required this.isMilestone,
    this.milestoneLabel,
  });

  factory UpcomingEvent.fromJson(Map<String, dynamic> j) => UpcomingEvent(
        id: (j['id'] as num?)?.toInt() ?? 0,
        personId: (j['person_id'] as num?)?.toInt(),
        personName: (j['person_name'] as String?)?.trim() ?? '',
        personPhotoUrl: j['person_photo_url'] as String?,
        groupId: (j['group_id'] as num?)?.toInt(),
        groupName: j['group_name'] as String?,
        type: j['type'] as String? ?? '',
        description: j['description'] as String? ?? '',
        date: j['date'] as String? ?? '',
        daysRemaining: (j['days_remaining'] as num?)?.toInt() ?? 0,
        turningAge: (j['turning_age'] as num?)?.toInt(),
        yearsTogether: (j['years_together'] as num?)?.toInt(),
        yearsSince: (j['years_since'] as num?)?.toInt(),
        yearsSinceText: j['years_since_text'] as String?,
        calendarSystem: j['calendar_system'] as String? ?? 'gregorian',
        lunarLabel: j['lunar_label'] as String?,
        isLeapMonth: j['is_leap_month'] as bool? ?? false,
        isMilestone: j['is_milestone'] as bool? ?? false,
        milestoneLabel: j['milestone_label'] as String?,
      );

  /// Whether this event belongs to a group (or otherwise has no person).
  bool get isGroupEvent => personId == null;

  /// Whether tapping the card can open a person profile.
  bool get hasPerson => personId != null;

  /// Name to show for the event: the person, then the group, then a fallback.
  String get displayName {
    final person = personName.trim();
    if (person.isNotEmpty) return person;
    final group = groupName?.trim() ?? '';
    if (group.isNotEmpty) return group;
    return isGroupEvent ? 'Group event' : 'Someone';
  }

  /// Memorial elapsed-years text, when the server supplies it.
  String? get memorialLabel {
    final text = yearsSinceText?.trim() ?? '';
    if (text.isNotEmpty) return text;
    if (yearsSince != null) {
      final years = yearsSince!;
      return years == 1 ? '1 year since' : '$years years since';
    }
    return null;
  }
}

class DashboardData {
  final List<UpcomingEvent> today;
  final List<UpcomingEvent> thisWeek;
  final List<UpcomingEvent> thisMonth;
  final List<UpcomingEvent> later;

  const DashboardData(
      {required this.today, required this.thisWeek, required this.thisMonth, required this.later});

  factory DashboardData.fromJson(Map<String, dynamic> j) => DashboardData(
        today: (j['today'] as List<dynamic>? ?? [])
            .whereType<Map>()
            .map((e) => UpcomingEvent.fromJson(Map<String, dynamic>.from(e)))
            .toList(),
        thisWeek: (j['this_week'] as List<dynamic>? ?? [])
            .whereType<Map>()
            .map((e) => UpcomingEvent.fromJson(Map<String, dynamic>.from(e)))
            .toList(),
        thisMonth: (j['this_month'] as List<dynamic>? ?? [])
            .whereType<Map>()
            .map((e) => UpcomingEvent.fromJson(Map<String, dynamic>.from(e)))
            .toList(),
        later: (j['later'] as List<dynamic>? ?? [])
            .whereType<Map>()
            .map((e) => UpcomingEvent.fromJson(Map<String, dynamic>.from(e)))
            .toList(),
      );

  bool get isEmpty => today.isEmpty && thisWeek.isEmpty && thisMonth.isEmpty && later.isEmpty;

  int get totalCount => today.length + thisWeek.length + thisMonth.length + later.length;
}
